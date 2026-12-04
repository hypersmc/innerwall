package reconcile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// fakeKernel is an nft.Runner that models the owned table: it interprets
// every script the applier emits, statement by statement, on a copy of
// the table, and installs the copy only when the whole script succeeds,
// as `nft -f` commits one transaction or nothing. It refuses what the
// kernel refuses: an element or object that does not exist, a rule or a
// remaining reference to a set that does not exist. Failures can be
// injected for the next Apply calls.
type fakeKernel struct {
	mu       sync.Mutex
	table    *fkTable
	failNext int
	applies  []string
	// onCommit, when set, is called with the table after every committed
	// transaction.
	onCommit func(*fkTable)
}

type fkTable struct {
	comment string
	hasGens bool
	gens    map[string]uint64
	hasDirs bool
	dirs    map[uint32]nft.DirectionRecord
	sets    map[string]map[string]bool
	chains  map[string][]string
}

func (t *fkTable) clone() *fkTable {
	if t == nil {
		return nil
	}
	c := *t
	c.gens = maps.Clone(t.gens)
	c.dirs = maps.Clone(t.dirs)
	c.sets = map[string]map[string]bool{}
	for k, v := range t.sets {
		c.sets[k] = maps.Clone(v)
	}
	c.chains = map[string][]string{}
	for k, v := range t.chains {
		c.chains[k] = slices.Clone(v)
	}
	return &c
}

func newTable() *fkTable {
	return &fkTable{gens: map[string]uint64{}, dirs: map[uint32]nft.DirectionRecord{}, sets: map[string]map[string]bool{}, chains: map[string][]string{}}
}

var errInjected = errors.New("injected kernel failure")

func (k *fakeKernel) fail(n int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.failNext = n
}

func (k *fakeKernel) snapshot() *fkTable {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.table.clone()
}

func (k *fakeKernel) applied() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.applies)
}

// drop removes the table: the local kill switch.
func (k *fakeKernel) drop() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.table = nil
}

func (k *fakeKernel) Apply(_ context.Context, script string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.failNext > 0 {
		k.failNext--
		return errInjected
	}
	next, err := interpret(k.table.clone(), script)
	if err != nil {
		return fmt.Errorf("fake nft: %w\n%s", err, script)
	}
	k.table = next
	k.applies = append(k.applies, script)
	if k.onCommit != nil {
		k.onCommit(next.clone())
	}
	return nil
}

func (k *fakeKernel) List(context.Context, string) (string, error) { return "", nil }

func (k *fakeKernel) Tables(context.Context) ([]string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.table == nil {
		return nil, nil
	}
	return []string{nft.DefaultTable}, nil
}

func (k *fakeKernel) Inspect(context.Context, string) (nft.Installed, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t := k.table
	if t == nil {
		return nft.Installed{}, nil
	}
	inst := nft.Installed{Present: true, Layout: t.comment, HasGenerations: t.hasGens, HasDirections: t.hasDirs}
	for name := range t.chains {
		inst.Chains = append(inst.Chains, name)
	}
	slices.Sort(inst.Chains)
	if t.hasGens {
		inst.Generations = maps.Clone(t.gens)
	}
	if t.hasDirs {
		inst.Directions = maps.Clone(t.dirs)
	}
	return inst, nil
}

var (
	reStmt = regexp.MustCompile(`^(add|delete|flush) (map|element|set|chain|rule) inet (\S+) (\S+)(?: (.*))?$`)
	reRef  = regexp.MustCompile(`@(\S+)`)
)

// interpret applies script to t (nil: no table) and returns the result.
func interpret(t *fkTable, script string) (*fkTable, error) {
	lines := strings.Split(strings.TrimRight(script, "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		switch {
		case line == "":
		case strings.HasPrefix(line, "table inet ") && strings.HasSuffix(line, "{}"):
			if t == nil {
				t = newTable()
			}
		case strings.HasPrefix(line, "delete table inet "):
			if t == nil {
				return nil, errors.New("delete of an absent table")
			}
			t = nil
		case strings.HasPrefix(line, "table inet ") && strings.HasSuffix(line, "{"):
			if t == nil {
				t = newTable()
			}
			n, err := block(t, lines[i+1:])
			if err != nil {
				return nil, err
			}
			i += n + 1
		default:
			if t == nil {
				return nil, fmt.Errorf("%q on an absent table", line)
			}
			if err := statement(t, line); err != nil {
				return nil, err
			}
		}
	}
	if t != nil {
		for name, rules := range t.chains {
			for _, r := range rules {
				for _, m := range reRef.FindAllStringSubmatch(r, -1) {
					if _, ok := t.sets[m[1]]; !ok {
						return nil, fmt.Errorf("chain %s references missing set %s", name, m[1])
					}
				}
			}
		}
	}
	return t, nil
}

// block reads a table block's body up to its closing brace and returns
// the lines consumed before it.
func block(t *fkTable, lines []string) (int, error) {
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		switch {
		case line == "}":
			return i, nil
		case strings.HasPrefix(line, "comment "):
			c, err := strconv.Unquote(strings.TrimPrefix(line, "comment "))
			if err != nil {
				return 0, err
			}
			t.comment = c
		case strings.HasPrefix(line, "map ") || strings.HasPrefix(line, "set ") || strings.HasPrefix(line, "chain "):
			kind, name := strings.Fields(line)[0], strings.Fields(line)[1]
			var body []string
			j := i + 1
			for ; j < len(lines) && strings.TrimSpace(lines[j]) != "}"; j++ {
				body = append(body, strings.TrimSpace(lines[j]))
			}
			i = j
			switch kind {
			case "map":
				if err := defineMap(t, name); err != nil {
					return 0, err
				}
				for _, b := range body {
					if el, ok := strings.CutPrefix(b, "elements = "); ok {
						if err := addElements(t, name, el); err != nil {
							return 0, err
						}
					}
				}
			case "set":
				t.sets[name] = map[string]bool{}
				for _, b := range body {
					if el, ok := strings.CutPrefix(b, "elements = "); ok {
						if err := addElements(t, name, el); err != nil {
							return 0, err
						}
					}
				}
			case "chain":
				t.chains[name] = slices.Clone(body[1:])
			}
		default:
			return 0, fmt.Errorf("unknown table body line %q", line)
		}
	}
	return 0, errors.New("unterminated table block")
}

func defineMap(t *fkTable, name string) error {
	switch name {
	case nft.GenerationMap:
		t.hasGens = true
	case nft.DirectionMap:
		t.hasDirs = true
	default:
		return fmt.Errorf("unknown map %s", name)
	}
	return nil
}

func statement(t *fkTable, line string) error {
	m := reStmt.FindStringSubmatch(line)
	if m == nil {
		return fmt.Errorf("unknown statement %q", line)
	}
	verb, kind, name, rest := m[1], m[2], m[4], m[5]
	switch verb + " " + kind {
	case "add map":
		return defineMap(t, name)
	case "add set":
		if _, ok := t.sets[name]; !ok {
			t.sets[name] = map[string]bool{}
		}
	case "flush set":
		if _, ok := t.sets[name]; !ok {
			return fmt.Errorf("flush of missing set %s", name)
		}
		t.sets[name] = map[string]bool{}
	case "delete set":
		if _, ok := t.sets[name]; !ok {
			return fmt.Errorf("delete of missing set %s", name)
		}
		delete(t.sets, name)
	case "add chain":
		if _, ok := t.chains[name]; !ok {
			t.chains[name] = nil
		}
	case "flush chain":
		if _, ok := t.chains[name]; !ok {
			return fmt.Errorf("flush of missing chain %s", name)
		}
		t.chains[name] = nil
	case "delete chain":
		if r, ok := t.chains[name]; !ok || len(r) > 0 {
			return fmt.Errorf("delete of missing or non-empty chain %s", name)
		}
		delete(t.chains, name)
	case "add rule":
		if _, ok := t.chains[name]; !ok {
			return fmt.Errorf("rule in missing chain %s", name)
		}
		t.chains[name] = append(t.chains[name], rest)
	case "add element":
		return addElements(t, name, rest)
	case "delete element":
		return deleteElements(t, name, rest)
	default:
		return fmt.Errorf("unknown statement %q", line)
	}
	return nil
}

func entries(braced string) []string {
	s := strings.TrimSpace(braced)
	s = strings.TrimSuffix(strings.TrimPrefix(s, "{"), "}")
	var out []string
	for _, e := range strings.Split(s, ",") {
		if e = strings.TrimSpace(e); e != "" {
			out = append(out, e)
		}
	}
	return out
}

func words(s string) ([]uint32, error) {
	var out []uint32
	for _, w := range strings.Split(s, " . ") {
		v, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimSpace(w), "0x"), 16, 32)
		if err != nil {
			return nil, err
		}
		out = append(out, uint32(v))
	}
	return out, nil
}

func genKey(k []uint32) string { return fmt.Sprintf("%08x%08x%08x%08x", k[0], k[1], k[2], k[3]) }

func addElements(t *fkTable, name, braced string) error {
	for _, e := range entries(braced) {
		switch name {
		case nft.GenerationMap, nft.DirectionMap:
			if !(name == nft.GenerationMap && t.hasGens || name == nft.DirectionMap && t.hasDirs) {
				return fmt.Errorf("element in missing map %s", name)
			}
			k, v, ok := strings.Cut(e, " : ")
			if !ok {
				return fmt.Errorf("map element %q", e)
			}
			kw, err := words(k)
			if err != nil {
				return err
			}
			vw, err := words(v)
			if err != nil {
				return err
			}
			if name == nft.GenerationMap {
				if _, held := t.gens[genKey(kw)]; !held {
					t.gens[genKey(kw)] = uint64(vw[0])<<32 | uint64(vw[1])
				}
				continue
			}
			if _, held := t.dirs[kw[0]]; !held {
				t.dirs[kw[0]] = nft.DirectionRecord{
					Revision: uint64(vw[0])<<32 | uint64(vw[1]), Mode: innerwallv1.EnforcementMode(vw[2]),
					ActivatedAt: time.Unix(0, int64(uint64(vw[3])<<32|uint64(vw[4]))).UTC(),
				}
			}
		default:
			s, ok := t.sets[name]
			if !ok {
				return fmt.Errorf("element in missing set %s", name)
			}
			s[e] = true
		}
	}
	return nil
}

func deleteElements(t *fkTable, name, braced string) error {
	for _, e := range entries(braced) {
		switch name {
		case nft.GenerationMap:
			kw, err := words(e)
			if err != nil {
				return err
			}
			if _, ok := t.gens[genKey(kw)]; !ok {
				return fmt.Errorf("delete of missing generation %s", e)
			}
			delete(t.gens, genKey(kw))
		case nft.DirectionMap:
			kw, err := words(e)
			if err != nil {
				return err
			}
			if _, ok := t.dirs[kw[0]]; !ok {
				return fmt.Errorf("delete of missing direction %s", e)
			}
			delete(t.dirs, kw[0])
		default:
			s, ok := t.sets[name]
			if !ok || !s[e] {
				return fmt.Errorf("delete of missing element %s in %s", e, name)
			}
			delete(s, e)
		}
	}
	return nil
}

// members returns a set's members by kernel key, both families.
func (t *fkTable) members(key string) []string {
	var out []string
	for _, v6 := range []bool{false, true} {
		for m := range t.sets[nft.SetName(key, v6)] {
			out = append(out, m)
		}
	}
	slices.Sort(out)
	return out
}

// referencedKeys returns the kernel keys of the sets the inbound chain
// references.
func (t *fkTable) referencedKeys() []string {
	seen := map[string]bool{}
	for _, r := range t.chains[nft.ChainName] {
		for _, m := range reRef.FindAllStringSubmatch(r, -1) {
			key := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(m[1], "s_"), "_v4"), "_v6")
			seen[key] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}
