// Package nfttest is a model of the owned nftables table for tests: an
// nft.Runner that interprets the scripts the applier emits and commits
// each one whole or not at all, so code above the applier can be tested
// against what the kernel would hold without privileges.
package nfttest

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

// Kernel is an nft.Runner that models the owned table: it interprets
// every script the applier emits, statement by statement, on a copy of
// the table, and installs the copy only when the whole script succeeds,
// as `nft -f` commits one transaction or nothing. It refuses what the
// kernel refuses: an element or object that does not exist, a rule or a
// remaining reference to a set that does not exist. Failures can be
// injected for the next Apply calls.
type Kernel struct {
	mu       sync.Mutex
	table    *Table
	failNext int
	applies  []string
	// OnCommit, when set, is called with the table after every committed
	// transaction.
	OnCommit func(*Table)
}

// Table is the modeled owned table. Sets and chains are keyed by their
// kernel names; Gens and Dirs are the generation and direction maps.
type Table struct {
	Comment string
	HasGens bool
	Gens    map[string]uint64
	HasDirs bool
	Dirs    map[uint32]nft.DirectionRecord
	Sets    map[string]map[string]bool
	Chains  map[string][]string
}

// Clone returns a deep copy; nil for a nil table.
func (t *Table) Clone() *Table {
	if t == nil {
		return nil
	}
	c := *t
	c.Gens = maps.Clone(t.Gens)
	c.Dirs = maps.Clone(t.Dirs)
	c.Sets = map[string]map[string]bool{}
	for k, v := range t.Sets {
		c.Sets[k] = maps.Clone(v)
	}
	c.Chains = map[string][]string{}
	for k, v := range t.Chains {
		c.Chains[k] = slices.Clone(v)
	}
	return &c
}

func newTable() *Table {
	return &Table{Gens: map[string]uint64{}, Dirs: map[uint32]nft.DirectionRecord{}, Sets: map[string]map[string]bool{}, Chains: map[string][]string{}}
}

// ErrInjected is the error of an injected failure.
var ErrInjected = errors.New("injected kernel failure")

// Fail makes the next n Apply calls fail with ErrInjected; 0 clears it.
func (k *Kernel) Fail(n int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.failNext = n
}

// Snapshot returns a copy of the table; nil when there is none.
func (k *Kernel) Snapshot() *Table {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.table.Clone()
}

// Applied returns every committed script, in order.
func (k *Kernel) Applied() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.applies)
}

// Drop removes the table: the local kill switch.
func (k *Kernel) Drop() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.table = nil
}

// Apply implements nft.Runner.
func (k *Kernel) Apply(_ context.Context, script string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.failNext > 0 {
		k.failNext--
		return ErrInjected
	}
	next, err := interpret(k.table.Clone(), script)
	if err != nil {
		return fmt.Errorf("fake nft: %w\n%s", err, script)
	}
	k.table = next
	k.applies = append(k.applies, script)
	if k.OnCommit != nil {
		k.OnCommit(next.Clone())
	}
	return nil
}

// List implements nft.Runner; it lists nothing.
func (k *Kernel) List(context.Context, string) (string, error) { return "", nil }

// Tables implements nft.Runner.
func (k *Kernel) Tables(context.Context) ([]string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.table == nil {
		return nil, nil
	}
	return []string{nft.DefaultTable}, nil
}

// Inspect implements nft.Runner.
func (k *Kernel) Inspect(context.Context, string) (nft.Installed, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t := k.table
	if t == nil {
		return nft.Installed{}, nil
	}
	inst := nft.Installed{Present: true, Layout: t.Comment, HasGenerations: t.HasGens, HasDirections: t.HasDirs}
	for name := range t.Chains {
		inst.Chains = append(inst.Chains, name)
	}
	slices.Sort(inst.Chains)
	if t.HasGens {
		inst.Generations = maps.Clone(t.Gens)
	}
	if t.HasDirs {
		inst.Directions = maps.Clone(t.Dirs)
	}
	return inst, nil
}

var (
	reStmt = regexp.MustCompile(`^(add|delete|flush) (map|element|set|chain|rule) inet (\S+) (\S+)(?: (.*))?$`)
	reRef  = regexp.MustCompile(`@(\S+)`)
)

// interpret applies script to t (nil: no table) and returns the result.
func interpret(t *Table, script string) (*Table, error) {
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
		for name, rules := range t.Chains {
			for _, r := range rules {
				for _, m := range reRef.FindAllStringSubmatch(r, -1) {
					if _, ok := t.Sets[m[1]]; !ok {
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
func block(t *Table, lines []string) (int, error) {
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
			t.Comment = c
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
				t.Sets[name] = map[string]bool{}
				for _, b := range body {
					if el, ok := strings.CutPrefix(b, "elements = "); ok {
						if err := addElements(t, name, el); err != nil {
							return 0, err
						}
					}
				}
			case "chain":
				t.Chains[name] = slices.Clone(body[1:])
			}
		default:
			return 0, fmt.Errorf("unknown table body line %q", line)
		}
	}
	return 0, errors.New("unterminated table block")
}

func defineMap(t *Table, name string) error {
	switch name {
	case nft.GenerationMap:
		t.HasGens = true
	case nft.DirectionMap:
		t.HasDirs = true
	default:
		return fmt.Errorf("unknown map %s", name)
	}
	return nil
}

func statement(t *Table, line string) error {
	m := reStmt.FindStringSubmatch(line)
	if m == nil {
		return fmt.Errorf("unknown statement %q", line)
	}
	verb, kind, name, rest := m[1], m[2], m[4], m[5]
	switch verb + " " + kind {
	case "add map":
		return defineMap(t, name)
	case "add set":
		if _, ok := t.Sets[name]; !ok {
			t.Sets[name] = map[string]bool{}
		}
	case "flush set":
		if _, ok := t.Sets[name]; !ok {
			return fmt.Errorf("flush of missing set %s", name)
		}
		t.Sets[name] = map[string]bool{}
	case "delete set":
		if _, ok := t.Sets[name]; !ok {
			return fmt.Errorf("delete of missing set %s", name)
		}
		delete(t.Sets, name)
	case "add chain":
		if _, ok := t.Chains[name]; !ok {
			t.Chains[name] = nil
		}
	case "flush chain":
		if _, ok := t.Chains[name]; !ok {
			return fmt.Errorf("flush of missing chain %s", name)
		}
		t.Chains[name] = nil
	case "delete chain":
		if r, ok := t.Chains[name]; !ok || len(r) > 0 {
			return fmt.Errorf("delete of missing or non-empty chain %s", name)
		}
		delete(t.Chains, name)
	case "add rule":
		if _, ok := t.Chains[name]; !ok {
			return fmt.Errorf("rule in missing chain %s", name)
		}
		t.Chains[name] = append(t.Chains[name], rest)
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

func addElements(t *Table, name, braced string) error {
	for _, e := range entries(braced) {
		switch name {
		case nft.GenerationMap, nft.DirectionMap:
			if (name != nft.GenerationMap || !t.HasGens) && (name != nft.DirectionMap || !t.HasDirs) {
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
				if _, held := t.Gens[genKey(kw)]; !held {
					t.Gens[genKey(kw)] = uint64(vw[0])<<32 | uint64(vw[1])
				}
				continue
			}
			if _, held := t.Dirs[kw[0]]; !held {
				t.Dirs[kw[0]] = nft.DirectionRecord{
					Revision: uint64(vw[0])<<32 | uint64(vw[1]), Mode: innerwallv1.EnforcementMode(vw[2]), //nolint:gosec // an enum number, as the applier writes it
					ActivatedAt: time.Unix(0, int64(uint64(vw[3])<<32|uint64(vw[4]))).UTC(), //nolint:gosec // the bits the applier wrote
				}
			}
		default:
			s, ok := t.Sets[name]
			if !ok {
				return fmt.Errorf("element in missing set %s", name)
			}
			s[e] = true
		}
	}
	return nil
}

func deleteElements(t *Table, name, braced string) error {
	for _, e := range entries(braced) {
		switch name {
		case nft.GenerationMap:
			kw, err := words(e)
			if err != nil {
				return err
			}
			if _, ok := t.Gens[genKey(kw)]; !ok {
				return fmt.Errorf("delete of missing generation %s", e)
			}
			delete(t.Gens, genKey(kw))
		case nft.DirectionMap:
			kw, err := words(e)
			if err != nil {
				return err
			}
			if _, ok := t.Dirs[kw[0]]; !ok {
				return fmt.Errorf("delete of missing direction %s", e)
			}
			delete(t.Dirs, kw[0])
		default:
			s, ok := t.Sets[name]
			if !ok || !s[e] {
				return fmt.Errorf("delete of missing element %s in %s", e, name)
			}
			delete(s, e)
		}
	}
	return nil
}

// Members returns a set's members by kernel key, both families.
func (t *Table) Members(key string) []string {
	var out []string
	for _, v6 := range []bool{false, true} {
		for m := range t.Sets[nft.SetName(key, v6)] {
			out = append(out, m)
		}
	}
	slices.Sort(out)
	return out
}

// ReferencedKeys returns the kernel keys of the sets the inbound chain
// references.
func (t *Table) ReferencedKeys() []string {
	seen := map[string]bool{}
	for _, r := range t.Chains[nft.ChainName] {
		for _, m := range reRef.FindAllStringSubmatch(r, -1) {
			key := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(m[1], "s_"), "_v4"), "_v6")
			seen[key] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}
