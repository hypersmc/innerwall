package reconcile

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce/nft"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// HostTarget is the id of the one target this release programs: the
// host's own network namespace (ADR-0024 decision 1).
const HostTarget = "host"

// ErrMalformed is returned for a piece of desired state the contract does
// not allow. It is refused before anything durable or in the kernel
// changes, and reported.
var ErrMalformed = errors.New("reconcile: malformed desired state")

// Direction is one direction's desired state as the agent holds it: the
// revision, the ordered segment ids, the mode and the barrier.
type Direction struct {
	Revision uint64                      `json:"revision"`
	Segments []string                    `json:"segments"`
	Mode     innerwallv1.EnforcementMode `json:"mode"`
	Barrier  map[string]uint64           `json:"barrier,omitempty"`
}

// Rule is one resolved rule of a segment.
type Rule struct {
	ID       string               `json:"id"`
	Protocol innerwallv1.Protocol `json:"protocol"`
	Ports    []nft.PortRange      `json:"ports,omitempty"`
	Sets     []string             `json:"sets,omitempty"`
}

// Segment is a held segment. Its id is the control plane's content
// address, an opaque key here.
type Segment struct {
	ID    string `json:"id"`
	Rules []Rule `json:"rules"`
}

// Set is a held set: its members at one generation. A held Set is never
// changed in place; a change replaces it.
type Set struct {
	ID         string                     `json:"id"`
	Element    innerwallv1.SetElementType `json:"element"`
	Reach      innerwallv1.Reach          `json:"reach"`
	Generation uint64                     `json:"generation"`
	Members    []string                   `json:"members,omitempty"`
}

// Held is everything the agent holds for one target, which is exactly
// what it persists: the desired state, the structure last activated, and
// the segments and sets either one names.
//
// Active is kept so that the structure the kernel enforces while a new
// desired revision waits for its sets can still take changes of
// membership (the barrier is a floor, not a snapshot), across a restart
// as well as within one process.
type Held struct {
	Target   string   `json:"target"`
	Features []string `json:"required_features,omitempty"`
	// Desired is the inbound direction's desired state.
	Desired *Direction `json:"desired"`
	// Active is the inbound structure most recently activated; nil before
	// the first activation.
	Active   *Direction          `json:"active,omitempty"`
	Segments map[string]*Segment `json:"segments"`
	Sets     map[string]*Set     `json:"sets"`
}

// clone returns a copy whose maps can be changed without touching h. The
// values are shared, because a held segment, set or direction is replaced
// and never changed in place.
func (h *Held) clone() *Held {
	out := *h
	out.Segments = maps.Clone(h.Segments)
	out.Sets = maps.Clone(h.Sets)
	if out.Segments == nil {
		out.Segments = map[string]*Segment{}
	}
	if out.Sets == nil {
		out.Sets = map[string]*Set{}
	}
	return &out
}

// KernelKey returns the key a set is installed under: the first 128 bits
// of its id. The applier names kernel sets and generation map entries
// with it (nft.SetName, nft.GenerationMap), so set names derive from set
// ids; a desired state in which two held sets share a key is refused.
func KernelKey(setID string) string { return setID[:32] }

func validSetID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func malformed(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMalformed, fmt.Sprintf(format, args...))
}

// directionFrom validates a wire direction and returns it as held.
func directionFrom(d *innerwallv1.DirectionDesired) (*Direction, error) {
	if d == nil {
		return nil, malformed("no inbound desired state")
	}
	if d.GetDirection() != innerwallv1.Direction_DIRECTION_INBOUND {
		return nil, malformed("the inbound desired state names direction %s", d.GetDirection())
	}
	if d.GetRevision() == 0 {
		return nil, malformed("desired revision 0")
	}
	switch d.GetMode() {
	case innerwallv1.EnforcementMode_ENFORCEMENT_MODE_VISIBILITY, innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION, innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED:
	case innerwallv1.EnforcementMode_ENFORCEMENT_MODE_UNSPECIFIED:
		return nil, malformed("revision %d names no mode", d.GetRevision())
	default:
		return nil, malformed("revision %d names mode %d", d.GetRevision(), d.GetMode())
	}
	out := &Direction{Revision: d.GetRevision(), Mode: d.GetMode()}
	for _, id := range d.GetSegmentIds() {
		if err := checkSegmentID(id); err != nil {
			return nil, err
		}
		if slices.Contains(out.Segments, id) {
			return nil, malformed("revision %d names segment %s twice", d.GetRevision(), id)
		}
		out.Segments = append(out.Segments, id)
	}
	if len(d.GetBarrier()) > 0 {
		out.Barrier = make(map[string]uint64, len(d.GetBarrier()))
		for id, floor := range d.GetBarrier() {
			if !validSetID(id) {
				return nil, malformed("barrier names set id %q", id)
			}
			out.Barrier[id] = floor
		}
	}
	return out, nil
}

func checkSegmentID(id string) error {
	if id == "" || len(id) > 256 || strings.ContainsFunc(id, func(r rune) bool { return r < 0x21 || r > 0x7e }) {
		return malformed("segment id %q", id)
	}
	return nil
}

// segmentFrom validates a wire segment and returns it as held.
func segmentFrom(s *innerwallv1.Segment) (*Segment, error) {
	if err := checkSegmentID(s.GetId()); err != nil {
		return nil, err
	}
	out := &Segment{ID: s.GetId()}
	seen := map[string]bool{}
	for _, r := range s.GetRules() {
		id := r.GetRuleId()
		if id == "" || len(id) > 256 || strings.ContainsAny(id, "\"\n\\") {
			return nil, malformed("segment %s: rule id %q", s.GetId(), id)
		}
		if seen[id] {
			return nil, malformed("segment %s: rule %s appears twice", s.GetId(), id)
		}
		seen[id] = true
		switch r.GetProtocol() {
		case innerwallv1.Protocol_PROTOCOL_TCP, innerwallv1.Protocol_PROTOCOL_UDP, innerwallv1.Protocol_PROTOCOL_ICMP:
		case innerwallv1.Protocol_PROTOCOL_UNSPECIFIED:
			return nil, malformed("segment %s: rule %s names no protocol", s.GetId(), id)
		default:
			return nil, malformed("segment %s: rule %s names protocol %d", s.GetId(), id, r.GetProtocol())
		}
		rule := Rule{ID: id, Protocol: r.GetProtocol()}
		for _, p := range r.GetPorts() {
			if p.GetStart() == 0 || p.GetStart() > p.GetEnd() || p.GetEnd() > 65535 {
				return nil, malformed("segment %s: rule %s: port range %d-%d", s.GetId(), id, p.GetStart(), p.GetEnd())
			}
			rule.Ports = append(rule.Ports, nft.PortRange{Start: p.GetStart(), End: p.GetEnd()})
		}
		for _, sid := range r.GetSetIds() {
			if !validSetID(sid) {
				return nil, malformed("segment %s: rule %s references set id %q", s.GetId(), id, sid)
			}
			if !slices.Contains(rule.Sets, sid) {
				rule.Sets = append(rule.Sets, sid)
			}
		}
		out.Rules = append(out.Rules, rule)
	}
	return out, nil
}

// setFrom validates a wire set and returns it as held, members in
// canonical form, sorted and unique.
func setFrom(s *innerwallv1.PeerSet) (*Set, error) {
	if !validSetID(s.GetSetId()) {
		return nil, malformed("set id %q", s.GetSetId())
	}
	if err := checkSetKind(s.GetSetId(), s.GetElementType(), s.GetReach()); err != nil {
		return nil, err
	}
	if s.GetGeneration() == 0 {
		return nil, malformed("set %s at generation 0", s.GetSetId())
	}
	members, err := canonicalMembers(s.GetSetId(), s.GetElementType(), s.GetMembers())
	if err != nil {
		return nil, err
	}
	return &Set{ID: s.GetSetId(), Element: s.GetElementType(), Reach: s.GetReach(), Generation: s.GetGeneration(), Members: members}, nil
}

func checkSetKind(id string, t innerwallv1.SetElementType, reach innerwallv1.Reach) error {
	switch t {
	case innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS, innerwallv1.SetElementType_SET_ELEMENT_TYPE_PREFIX:
	case innerwallv1.SetElementType_SET_ELEMENT_TYPE_UNSPECIFIED:
		return malformed("set %s names no element type", id)
	default:
		return malformed("set %s names element type %d", id, t)
	}
	switch reach {
	case innerwallv1.Reach_REACH_EXACT, innerwallv1.Reach_REACH_SERVICE, innerwallv1.Reach_REACH_APPROXIMATE, innerwallv1.Reach_REACH_UNSUPPORTED:
	case innerwallv1.Reach_REACH_UNSPECIFIED:
		return malformed("set %s names no reach", id)
	default:
		return malformed("set %s names reach %d", id, reach)
	}
	return nil
}

// canonicalMembers parses members as t says and returns them canonical,
// sorted and unique: bare unmapped addresses, or masked prefixes.
func canonicalMembers(setID string, t innerwallv1.SetElementType, members []string) ([]string, error) {
	out := make([]string, 0, len(members))
	for _, m := range members {
		c, err := canonicalMember(t, m)
		if err != nil {
			return nil, malformed("set %s: %v", setID, err)
		}
		out = append(out, c)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func canonicalMember(t innerwallv1.SetElementType, m string) (string, error) {
	switch t {
	case innerwallv1.SetElementType_SET_ELEMENT_TYPE_ADDRESS:
		a, err := netip.ParseAddr(m)
		if err != nil || a.Zone() != "" {
			return "", fmt.Errorf("member %q is not a host address", m)
		}
		return a.Unmap().String(), nil
	case innerwallv1.SetElementType_SET_ELEMENT_TYPE_PREFIX:
		p, err := netip.ParsePrefix(m)
		if err != nil || p.Addr().Zone() != "" {
			return "", fmt.Errorf("member %q is not a prefix", m)
		}
		if p.Addr().Is4In6() {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked().String(), nil
	case innerwallv1.SetElementType_SET_ELEMENT_TYPE_UNSPECIFIED:
		return "", errors.New("no element type")
	default:
		return "", fmt.Errorf("element type %d", t)
	}
}

// applyChange returns s with change applied. The caller has checked the
// base.
func applyChange(s *Set, c *innerwallv1.PeerSetChange) (*Set, error) {
	if c.GetToGeneration() <= c.GetFromGeneration() {
		return nil, malformed("set %s: change from generation %d to %d", s.ID, c.GetFromGeneration(), c.GetToGeneration())
	}
	added, err := canonicalMembers(s.ID, s.Element, c.GetAdded())
	if err != nil {
		return nil, err
	}
	removed, err := canonicalMembers(s.ID, s.Element, c.GetRemoved())
	if err != nil {
		return nil, err
	}
	members := slices.DeleteFunc(slices.Clone(s.Members), func(m string) bool {
		_, found := slices.BinarySearch(removed, m)
		return found
	})
	members = append(members, added...)
	slices.Sort(members)
	members = slices.Compact(members)
	return &Set{ID: s.ID, Element: s.Element, Reach: s.Reach, Generation: c.GetToGeneration(), Members: members}, nil
}

// waiting reports what keeps d from activating: the segments it names
// that are not held, and the sets those segments reference that are not
// held at or above their floor, each sorted by id.
func (h *Held) waiting(d *Direction) (missing []string, behind []*innerwallv1.SetBehindFloor) {
	seen := map[string]bool{}
	for _, sid := range d.Segments {
		seg := h.Segments[sid]
		if seg == nil {
			missing = append(missing, sid)
			continue
		}
		for _, r := range seg.Rules {
			for _, id := range r.Sets {
				if seen[id] {
					continue
				}
				seen[id] = true
				floor := max(d.Barrier[id], 1)
				var gen uint64
				if s := h.Sets[id]; s != nil {
					gen = s.Generation
				}
				if gen < floor {
					behind = append(behind, &innerwallv1.SetBehindFloor{SetId: id, Floor: floor, HeldGeneration: gen})
				}
			}
		}
	}
	slices.Sort(missing)
	slices.SortFunc(behind, func(a, b *innerwallv1.SetBehindFloor) int { return strings.Compare(a.GetSetId(), b.GetSetId()) })
	return missing, behind
}

// referenced returns the ids of the segments d names and of the sets they
// reference, as far as they are held.
func (h *Held) referenced(d *Direction) (segments, sets map[string]bool) {
	segments, sets = map[string]bool{}, map[string]bool{}
	if d == nil {
		return segments, sets
	}
	for _, sid := range d.Segments {
		segments[sid] = true
		if seg := h.Segments[sid]; seg != nil {
			for _, r := range seg.Rules {
				for _, id := range r.Sets {
					sets[id] = true
				}
			}
		}
	}
	return segments, sets
}

// ruleIDs returns the ids of the rules d's segments hold, sorted.
func (h *Held) ruleIDs(d *Direction) []string {
	var ids []string
	for _, sid := range d.Segments {
		if seg := h.Segments[sid]; seg != nil {
			for _, r := range seg.Rules {
				if len(r.Sets) > 0 {
					ids = append(ids, r.ID)
				}
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// model builds the applier's model of d from the held segments and sets,
// every rule given its value from marks. A visibility direction models to
// no rules and no sets. A rule that references no set admits nobody and
// is left out. The caller has checked that d is not waiting.
func (h *Held) model(d *Direction, marks map[string]uint32) (*nft.Inbound, error) {
	out := &nft.Inbound{Mode: d.Mode}
	if d.Mode != innerwallv1.EnforcementMode_ENFORCEMENT_MODE_ENFORCED && d.Mode != innerwallv1.EnforcementMode_ENFORCEMENT_MODE_SIMULATION {
		return out, nil
	}
	keys := map[string]string{}
	rules := map[string]bool{}
	for _, sid := range d.Segments {
		seg := h.Segments[sid]
		if seg == nil {
			return nil, fmt.Errorf("reconcile: segment %s is not held", sid)
		}
		for _, r := range seg.Rules {
			if len(r.Sets) == 0 {
				continue
			}
			if rules[r.ID] {
				return nil, malformed("rule %s appears in two segments of revision %d", r.ID, d.Revision)
			}
			rules[r.ID] = true
			rule := nft.Rule{ID: r.ID, Protocol: r.Protocol, Ports: slices.Clone(r.Ports), Mark: marks[r.ID]}
			for _, id := range r.Sets {
				s := h.Sets[id]
				if s == nil {
					return nil, fmt.Errorf("reconcile: set %s is not held", id)
				}
				key := KernelKey(id)
				if other, ok := keys[key]; ok && other != id {
					return nil, malformed("sets %s and %s share the kernel key %s", other, id, key)
				}
				if _, ok := keys[key]; !ok {
					keys[key] = id
					t := nft.ElementHosts
					if s.Element == innerwallv1.SetElementType_SET_ELEMENT_TYPE_PREFIX {
						t = nft.ElementPrefixes
					}
					out.Sets = append(out.Sets, nft.Set{ID: key, Type: t, Members: slices.Clone(s.Members), Generation: s.Generation})
				}
				rule.Sets = append(rule.Sets, key)
			}
			out.Rules = append(out.Rules, rule)
		}
	}
	slices.SortFunc(out.Sets, func(a, b nft.Set) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}
