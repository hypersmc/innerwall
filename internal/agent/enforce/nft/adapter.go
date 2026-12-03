package nft

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"
	"sync"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/rendered"
)

// Adapter produces the applier's model from a rendered WorkloadPolicy, the
// shape the wire still carries: peers listed per rule, and no sets or
// generations. It is the only code in this package that knows that shape,
// and it exists until the wire carries sets and their generations itself;
// then it is deleted and the model is fed from the wire.
//
// Every resolved rule gets private sets: one for its host addresses and
// one for its prefixes, each present only when the rule has such peers (a
// rule with no peers at all gets an empty host set, so its accepts still
// render and still read back). A set's id is derived from the rule id and
// the element type, so it is stable for as long as the rule exists.
//
// The adapter keeps every set's generation. It advances a generation
// exactly when that set's membership changes. On first sight of a set (a
// new rule, or any set after the daemon starts, since nothing here is
// persisted) the generation starts one past whatever generation the
// kernel's map holds for that id, or at 1: the adapter cannot know that
// the kernel holds the same members, so it never claims a generation the
// kernel already records for other members. The cost is that the first
// apply after a start writes each set's elements whole once.
type Adapter struct {
	mu   sync.Mutex
	sets map[string]adapted
}

type adapted struct {
	generation uint64
	members    []string
}

// NewAdapter returns an adapter that has seen no set.
func NewAdapter() *Adapter { return &Adapter{sets: map[string]adapted{}} }

// AdapterSetID returns the id of the set holding one rule's peers of one
// element type: the first 128 bits of a SHA-256 over both, in hexadecimal.
func AdapterSetID(ruleID string, t ElementType) string {
	sum := sha256.Sum256([]byte("innerwall rule peers\x00" + ruleID + "\x00" + t.String()))
	return hex.EncodeToString(sum[:16])
}

// Inbound returns the model of policy. marks gives every rule its region
// value; a rule without one is refused (ErrUnallocatedRule). installed is
// the generation the kernel's map records for each set id, as read back
// before this apply; nil when there is none. A visibility policy, or one
// of unspecified mode, models to a state with no rules and no sets.
func (a *Adapter) Inbound(policy *innerwallv1.WorkloadPolicy, marks map[string]uint32, installed map[string]uint64) (*Inbound, error) {
	policy = rendered.Canonical(policy)
	out := &Inbound{Mode: policy.GetMode()}
	if !carriesSets(policy.GetMode()) {
		return out, nil
	}
	if len(policy.GetInboundRules()) > MaxRules {
		return nil, fmt.Errorf("%w: %d rules, at most %d", ErrTooManyRules, len(policy.GetInboundRules()), MaxRules)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sets == nil {
		a.sets = map[string]adapted{}
	}
	for _, r := range policy.GetInboundRules() {
		mark, ok := marks[r.GetRuleId()]
		if !ok || mark == 0 || mark >= WouldBlockIndex {
			return nil, fmt.Errorf("%w: %s", ErrUnallocatedRule, r.GetRuleId())
		}
		rule := Rule{ID: r.GetRuleId(), Protocol: r.GetProtocol(), Mark: mark}
		for _, p := range r.GetPorts() {
			rule.Ports = append(rule.Ports, PortRange{Start: p.GetStart(), End: p.GetEnd()})
		}
		hosts, prefixes := splitPeers(r.GetPeerCidrs())
		if len(hosts) > 0 || len(prefixes) == 0 {
			out.Sets = append(out.Sets, a.set(AdapterSetID(rule.ID, ElementHosts), ElementHosts, hosts, installed))
			rule.Sets = append(rule.Sets, AdapterSetID(rule.ID, ElementHosts))
		}
		if len(prefixes) > 0 {
			out.Sets = append(out.Sets, a.set(AdapterSetID(rule.ID, ElementPrefixes), ElementPrefixes, prefixes, installed))
			rule.Sets = append(rule.Sets, AdapterSetID(rule.ID, ElementPrefixes))
		}
		out.Rules = append(out.Rules, rule)
	}
	slices.SortFunc(out.Sets, func(x, y Set) int {
		switch {
		case x.ID < y.ID:
			return -1
		case x.ID > y.ID:
			return 1
		}
		return 0
	})
	return out, nil
}

// set returns the set with id and members, advancing its generation past
// both the last one it had and the one the kernel records when the
// members are not the ones last seen. The caller holds the lock.
func (a *Adapter) set(id string, t ElementType, members []string, installed map[string]uint64) Set {
	prev, seen := a.sets[id]
	gen := prev.generation
	if !seen || !slices.Equal(prev.members, members) || prev.generation < installed[id] {
		gen = max(prev.generation, installed[id]) + 1
	}
	a.sets[id] = adapted{generation: gen, members: members}
	return Set{ID: id, Type: t, Members: slices.Clone(members), Generation: gen}
}

// splitPeers partitions canonical prefixes into host addresses (a /32 or
// /128, written bare) and prefixes, each sorted. A value that does not
// parse is dropped here: admission upstream never renders one, and a
// malformed element would fail the whole transaction.
func splitPeers(cidrs []string) (hosts, prefixes []string) {
	for _, c := range cidrs {
		p, err := netip.ParsePrefix(rendered.NormalizeCIDR(c))
		if err != nil || p.Addr().Zone() != "" {
			continue
		}
		p = p.Masked()
		if p.Bits() == p.Addr().BitLen() {
			hosts = append(hosts, p.Addr().String())
		} else {
			prefixes = append(prefixes, p.String())
		}
	}
	slices.Sort(hosts)
	slices.Sort(prefixes)
	return slices.Compact(hosts), slices.Compact(prefixes)
}
