package nft

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// The applier works on its own model of a target's inbound state: rules
// that reference sets, and sets that hold peers, each set carrying a
// generation (ADR-0024 decisions 2, 3 and 9). A rule holds no address and
// no generation; a set's members change without any rule changing. That
// separation is what lets a change of membership reach the kernel as
// element updates and nothing else, and lets the kernel record which
// generation of each set it holds.
//
// The desired-state path (agent/reconcile) builds the model from segments
// and sets; nothing in this file or in the renderer knows the wire.

// ElementType says what a set's members are, which decides the kind of
// kernel set that holds them.
type ElementType uint8

const (
	// ElementHosts members are single addresses (a /32 or /128 on the
	// wire). They go in plain sets: an element change to a plain set
	// touches that set alone, where one to an interval set makes the nft
	// command read every interval set in the ruleset (ADR-0024 decision 3).
	ElementHosts ElementType = 1
	// ElementPrefixes members are prefixes. They go in interval sets.
	ElementPrefixes ElementType = 2
)

// String names the element type.
func (t ElementType) String() string {
	switch t {
	case ElementHosts:
		return "hosts"
	case ElementPrefixes:
		return "prefixes"
	default:
		return fmt.Sprintf("element-type-%d", uint8(t))
	}
}

// PortRange is an inclusive range of destination ports.
type PortRange struct {
	Start, End uint32
}

// Rule is one resolved inbound rule: its id, one protocol, its ports, the
// region value its accepts write into the connection mark, and the sets
// that hold its peers, in the order its accepts are rendered.
type Rule struct {
	ID       string
	Protocol innerwallv1.Protocol
	Ports    []PortRange
	// Mark is the rule's region value, from 1, as the Allocator gives it.
	Mark uint32
	// Sets are the ids of the sets holding the rule's peers.
	Sets []string
}

// Set is one peer list: its id, the type of its members, the members, and
// the generation of that membership. The generation advances whenever the
// membership changes and at no other time a reader can rely on; equal
// generations of one set mean equal members.
type Set struct {
	// ID is 32 lowercase hexadecimal characters: 128 bits, which is also
	// the key the kernel's generation map records it under.
	ID   string
	Type ElementType
	// Members are bare addresses for ElementHosts and masked prefixes for
	// ElementPrefixes, IPv4 and IPv6 together, sorted and unique.
	Members    []string
	Generation uint64
}

// Inbound is a target's inbound state: the mode, the rules in the order the
// chain evaluates them, and every set a rule references, sorted by id. A
// visibility state holds no rules and no sets.
type Inbound struct {
	Mode  innerwallv1.EnforcementMode
	Rules []Rule
	Sets  []Set
}

// ErrInvalidModel is returned for an inbound state the renderer refuses.
// Everything that reaches the kernel is checked against it first, so a
// malformed state fails before any transaction is attempted.
var ErrInvalidModel = errors.New("nft: invalid inbound state")

// Set returns the set with id, or nil.
func (in *Inbound) Set(id string) *Set {
	if in == nil {
		return nil
	}
	for i := range in.Sets {
		if in.Sets[i].ID == id {
			return &in.Sets[i]
		}
	}
	return nil
}

// Generations returns each set's generation by set id.
func (in *Inbound) Generations() map[string]uint64 {
	out := map[string]uint64{}
	if in == nil {
		return out
	}
	for _, s := range in.Sets {
		out[s.ID] = s.Generation
	}
	return out
}

// Clone returns a deep copy.
func (in *Inbound) Clone() *Inbound {
	if in == nil {
		return nil
	}
	out := &Inbound{Mode: in.Mode}
	for _, r := range in.Rules {
		r.Ports = slices.Clone(r.Ports)
		r.Sets = slices.Clone(r.Sets)
		out.Rules = append(out.Rules, r)
	}
	for _, s := range in.Sets {
		s.Members = slices.Clone(s.Members)
		out.Sets = append(out.Sets, s)
	}
	return out
}

// Validate checks everything the renderer relies on: a visibility state
// holds nothing; every set id is well formed and unique, every member
// parses as its type says, and every generation is at least 1; every rule
// has an id, a region value inside the region, and at least one set, each
// defined once in the state.
func (in *Inbound) Validate() error {
	if in == nil {
		return fmt.Errorf("%w: no state", ErrInvalidModel)
	}
	if !carriesSets(in.Mode) {
		if len(in.Rules) > 0 || len(in.Sets) > 0 {
			return fmt.Errorf("%w: a %s state holds rules or sets", ErrInvalidModel, in.Mode)
		}
		return nil
	}
	if len(in.Rules) > MaxRules {
		return fmt.Errorf("%w: %d rules, at most %d", ErrTooManyRules, len(in.Rules), MaxRules)
	}
	sets := make(map[string]bool, len(in.Sets))
	for _, s := range in.Sets {
		if !validSetID(s.ID) {
			return fmt.Errorf("%w: set id %q is not 32 lowercase hexadecimal characters", ErrInvalidModel, s.ID)
		}
		if sets[s.ID] {
			return fmt.Errorf("%w: set %s defined twice", ErrInvalidModel, s.ID)
		}
		sets[s.ID] = true
		if s.Generation == 0 {
			return fmt.Errorf("%w: set %s has generation 0", ErrInvalidModel, s.ID)
		}
		for _, m := range s.Members {
			if err := checkMember(s.Type, m); err != nil {
				return fmt.Errorf("%w: set %s: %w", ErrInvalidModel, s.ID, err)
			}
		}
	}
	rules := make(map[string]bool, len(in.Rules))
	for _, r := range in.Rules {
		if r.ID == "" || strings.ContainsAny(r.ID, "\"\n\\") {
			return fmt.Errorf("%w: rule id %q", ErrInvalidModel, r.ID)
		}
		if rules[r.ID] {
			return fmt.Errorf("%w: rule %s appears twice", ErrInvalidModel, r.ID)
		}
		rules[r.ID] = true
		if r.Mark == 0 || r.Mark >= WouldBlockIndex {
			return fmt.Errorf("%w: %s", ErrUnallocatedRule, r.ID)
		}
		if len(r.Sets) == 0 {
			return fmt.Errorf("%w: rule %s references no set", ErrInvalidModel, r.ID)
		}
		for i, id := range r.Sets {
			if !sets[id] {
				return fmt.Errorf("%w: rule %s references set %s, which the state does not define", ErrInvalidModel, r.ID, id)
			}
			if slices.Contains(r.Sets[:i], id) {
				return fmt.Errorf("%w: rule %s references set %s twice", ErrInvalidModel, r.ID, id)
			}
		}
	}
	return nil
}

func validSetID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func checkMember(t ElementType, m string) error {
	switch t {
	case ElementHosts:
		a, err := netip.ParseAddr(m)
		if err != nil || a.Zone() != "" || a.Is4In6() || a.String() != m {
			return fmt.Errorf("member %q is not a canonical host address", m)
		}
	case ElementPrefixes:
		p, err := netip.ParsePrefix(m)
		if err != nil || p.Masked() != p || p.String() != m {
			return fmt.Errorf("member %q is not a canonical prefix", m)
		}
	default:
		return fmt.Errorf("unknown element type %d", uint8(t))
	}
	return nil
}

// sameStructure reports whether a and b install the same chain: the same
// mode, the same rules in the same order referencing the same sets, and
// the same sets by id and type. Membership and generations are not
// compared; a change of those alone is element updates.
func sameStructure(a, b *Inbound) bool {
	if a == nil || b == nil || a.Mode != b.Mode || len(a.Rules) != len(b.Rules) || len(a.Sets) != len(b.Sets) {
		return false
	}
	for i := range a.Rules {
		x, y := a.Rules[i], b.Rules[i]
		if x.ID != y.ID || x.Protocol != y.Protocol || x.Mark != y.Mark || !slices.Equal(x.Ports, y.Ports) || !slices.Equal(x.Sets, y.Sets) {
			return false
		}
	}
	for i := range a.Sets {
		if a.Sets[i].ID != b.Sets[i].ID || a.Sets[i].Type != b.Sets[i].Type {
			return false
		}
	}
	return true
}

// byFamily partitions members into IPv4 and IPv6, each sorted.
func byFamily(members []string) (v4, v6 []string) {
	for _, m := range members {
		if strings.Contains(m, ":") {
			v6 = append(v6, m)
		} else {
			v4 = append(v4, m)
		}
	}
	slices.Sort(v4)
	slices.Sort(v6)
	return v4, v6
}
