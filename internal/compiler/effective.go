package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"sort"

	"github.com/google/uuid"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/policy"
)

// The effective-state structure (ADR-0024 decisions 2, 3, 4, 10): peer
// sets stored once with a generation, content-addressed segments of
// resolved rules that reference sets, and per target and direction a
// desired state naming its segments, its mode and its barrier. Every
// value in an Effective is treated as immutable once built: a change
// replaces a set, segment or desired state with a new value, so copying
// the maps is a complete copy of the structure.

// ObserverEstate is the observer domain every set has in this release:
// the whole estate sees the same members. The identity carries the domain
// so that a narrower one (a node) names a different set.
const ObserverEstate = "estate"

// SetKind says what a set stands for.
type SetKind int32

// Set kinds.
const (
	// SetSelector is the workloads a label selector matches.
	SetSelector SetKind = 1
	// SetAddressGroup is the CIDRs of one address group.
	SetAddressGroup SetKind = 2
	// SetPrefixes is a fixed list of literal prefixes.
	SetPrefixes SetKind = 3
)

// ElementType is what a set's members are.
type ElementType int32

// Element types.
const (
	// ElementAddress members are host addresses.
	ElementAddress ElementType = 1
	// ElementPrefix members are prefixes.
	ElementPrefix ElementType = 2
)

// Reach is how a set's peers are reached, in the one vocabulary every
// surface uses. Every set in this release is exact.
type Reach int32

// Reach values.
const (
	ReachExact       Reach = 1
	ReachService     Reach = 2
	ReachApproximate Reach = 3
	ReachUnsupported Reach = 4
)

// SetIdentity is everything that names a set. Its id is the hash of its
// canonical serialization, so an edited selector is a different set and
// never a redefined one.
type SetIdentity struct {
	Kind SetKind
	// Selector is the canonical selector of a SetSelector set: values
	// sorted and deduplicated.
	Selector policy.Selector
	// AddressGroupID names the group of a SetAddressGroup set.
	AddressGroupID uuid.UUID
	// Prefixes are the normalized, sorted, deduplicated prefixes of a
	// SetPrefixes set.
	Prefixes       []string
	ObserverDomain string
	Element        ElementType
	Reach          Reach
}

// canonicalSetIdentity is the serialization a set id hashes. Field names
// are fixed here, apart from the Go names, so a rename never moves an id.
type canonicalSetIdentity struct {
	Kind     SetKind             `json:"kind"`
	Selector map[string][]string `json:"selector,omitempty"`
	Group    string              `json:"address_group,omitempty"`
	Prefixes []string            `json:"prefixes,omitempty"`
	Domain   string              `json:"observer_domain"`
	Element  ElementType         `json:"element"`
	Reach    Reach               `json:"reach"`
}

// ID returns the set id: the hex SHA-256 of the canonical serialization.
func (s *SetIdentity) ID() string {
	c := canonicalSetIdentity{Kind: s.Kind, Domain: s.ObserverDomain, Element: s.Element, Reach: s.Reach}
	switch s.Kind {
	case SetSelector:
		c.Selector = CanonicalSelector(s.Selector)
	case SetAddressGroup:
		c.Group = s.AddressGroupID.String()
	case SetPrefixes:
		c.Prefixes = s.Prefixes
	}
	return digest(c)
}

// CanonicalSelector returns a copy of s with each key's values sorted and
// deduplicated. A key with no values keeps an empty, non-nil list: it
// matches nothing, and that is part of what the selector says.
func CanonicalSelector(s policy.Selector) policy.Selector {
	if s == nil {
		return nil
	}
	out := make(policy.Selector, len(s))
	for k, vs := range s {
		c := append([]string{}, vs...)
		sort.Strings(c)
		out[k] = slices.Compact(c)
	}
	return out
}

// PeerSet is one stored set: its identity, its members, and the
// generation of that membership.
type PeerSet struct {
	ID       string
	Identity SetIdentity
	// Members are sorted and deduplicated: addresses in their unmapped
	// textual form for an address set, normalized prefixes otherwise.
	Members []string
	// Generation advances on every change of Members and at no other
	// time. Generations are drawn from one estate-wide counter, so a set
	// removed and later needed again never reuses a generation it had.
	Generation uint64
}

// SegmentRule is one resolved rule inside a segment: its id
// (`<authored-rule-id>/<protocol>`), one protocol, its ports, and the ids
// of the sets that hold its peers. It holds no address and no generation.
type SegmentRule struct {
	ID       string               `json:"id"`
	Protocol innerwallv1.Protocol `json:"protocol"`
	// Ports are sorted and deduplicated; nil means every port.
	Ports []PortRange `json:"ports,omitempty"`
	// Sets are sorted and deduplicated.
	Sets []string `json:"sets,omitempty"`
}

// PortRange is an inclusive port range inside a segment.
type PortRange struct {
	Start uint32 `json:"start"`
	End   uint32 `json:"end"`
}

// Segment is a content-addressed list of resolved rules, sorted by rule
// id. Workloads with the same rules hold the same segment.
type Segment struct {
	ID    string
	Rules []SegmentRule
}

type canonicalSegment struct {
	Rules []SegmentRule `json:"rules"`
}

// NewSegment builds the segment of rules: sorted by id, its id the hash
// of its canonical serialization.
func NewSegment(rules []SegmentRule) *Segment {
	rs := append([]SegmentRule{}, rules...)
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].ID < rs[j].ID })
	rs = slices.CompactFunc(rs, func(a, b SegmentRule) bool { return a.ID == b.ID })
	return &Segment{ID: digest(canonicalSegment{Rules: rs}), Rules: rs}
}

// Content returns the canonical serialization of the segment, the bytes
// its id is the hash of.
func (s *Segment) Content() []byte {
	b, err := json.Marshal(canonicalSegment{Rules: s.Rules})
	if err != nil {
		panic(err) // plain data; cannot fail
	}
	return b
}

// ParseSegment reads a segment from its canonical serialization.
func ParseSegment(id string, content []byte) (*Segment, error) {
	var c canonicalSegment
	if err := json.Unmarshal(content, &c); err != nil {
		return nil, err
	}
	return &Segment{ID: id, Rules: c.Rules}, nil
}

// Desired is the desired state of one direction of one target.
type Desired struct {
	// Revision advances when Segments, Mode or Barrier changes, and at
	// no other time.
	Revision uint64
	// Segments is the ordered segment list: baseline, then application.
	// This release has exactly one application segment.
	Segments []string
	Mode     innerwallv1.EnforcementMode
	// Barrier maps each referenced set to the minimum generation the
	// direction requires of it: the set's generation when the revision
	// was rendered.
	Barrier map[string]uint64
}

// IndexKind says what a label index entry points at.
type IndexKind int32

// Index entry kinds.
const (
	// IndexSet points at a selector set.
	IndexSet IndexKind = 1
	// IndexScope points at the scope of a ruleset.
	IndexScope IndexKind = 2
)

// Label is one label key and value.
type Label struct {
	Key   string
	Value string
}

// IndexRef is a selector the label index points at: a set id or a
// ruleset id, by kind.
type IndexRef struct {
	Kind IndexKind
	Ref  string
}

// IndexEntry is one row of the inverted label index.
type IndexEntry struct {
	Label
	IndexRef
}

// WorkloadBasis is what a workload looked like to the render that last
// built the structure: what a later render compares against to find the
// workloads that changed.
type WorkloadBasis struct {
	Labels map[string]string
	// Addresses are unmapped, sorted, deduplicated.
	Addresses []string
	Mode      innerwallv1.EnforcementMode
}

// AuthoredKind says which kind of authored object a basis row describes.
type AuthoredKind int32

// Authored kinds.
const (
	AuthoredRuleset      AuthoredKind = 1
	AuthoredService      AuthoredKind = 2
	AuthoredAddressGroup AuthoredKind = 3
)

// AuthoredKey names one authored object.
type AuthoredKey struct {
	Kind AuthoredKind
	ID   uuid.UUID
}

// AuthoredBasis is what an authored object looked like to the render that
// last built the structure.
type AuthoredBasis struct {
	// Digest is the hash of everything in the object that bears on a
	// render.
	Digest string
	// Scope is a ruleset's canonical scope while it is enabled, nil
	// otherwise: the workloads it held are found from it after it changes.
	Scope policy.Selector
}

// Effective is the whole persisted structure.
type Effective struct {
	Sets     map[string]*PeerSet
	Segments map[string]*Segment
	// Targets is the inbound desired state of each active workload; a
	// host is one target, and only the inbound direction has rules.
	Targets map[identity.WorkloadID]*Desired
	Index   map[Label]map[IndexRef]struct{}
	// The basis is what the structure was built from.
	Workloads map[identity.WorkloadID]*WorkloadBasis
	Authored  map[AuthoredKey]*AuthoredBasis
	// GenerationHigh is the highest set generation ever assigned.
	GenerationHigh uint64
}

// NewEffective returns the empty structure, which is what a database from
// before sets and segments holds.
func NewEffective() *Effective {
	return &Effective{
		Sets:      map[string]*PeerSet{},
		Segments:  map[string]*Segment{},
		Targets:   map[identity.WorkloadID]*Desired{},
		Index:     map[Label]map[IndexRef]struct{}{},
		Workloads: map[identity.WorkloadID]*WorkloadBasis{},
		Authored:  map[AuthoredKey]*AuthoredBasis{},
	}
}

// Clone copies the structure. Values are immutable, so copying the maps
// suffices; the index's inner maps are copied because the index is
// edited in place.
func (e *Effective) Clone() *Effective {
	out := &Effective{
		Sets:           maps.Clone(e.Sets),
		Segments:       maps.Clone(e.Segments),
		Targets:        maps.Clone(e.Targets),
		Index:          make(map[Label]map[IndexRef]struct{}, len(e.Index)),
		Workloads:      maps.Clone(e.Workloads),
		Authored:       maps.Clone(e.Authored),
		GenerationHigh: e.GenerationHigh,
	}
	for l, refs := range e.Index {
		out.Index[l] = maps.Clone(refs)
	}
	return out
}

// AddIndex records one index entry.
func (e *Effective) AddIndex(en IndexEntry) {
	refs, ok := e.Index[en.Label]
	if !ok {
		refs = map[IndexRef]struct{}{}
		e.Index[en.Label] = refs
	}
	refs[en.IndexRef] = struct{}{}
}

func (e *Effective) removeIndex(en IndexEntry) {
	refs, ok := e.Index[en.Label]
	if !ok {
		return
	}
	delete(refs, en.IndexRef)
	if len(refs) == 0 {
		delete(e.Index, en.Label)
	}
}

// IndexEntries returns every index entry, sorted.
func (e *Effective) IndexEntries() []IndexEntry {
	out := make([]IndexEntry, 0, len(e.Index))
	for l, refs := range e.Index {
		for r := range refs {
			out = append(out, IndexEntry{Label: l, IndexRef: r})
		}
	}
	sortEntries(out)
	return out
}

func sortEntries(es []IndexEntry) {
	sort.Slice(es, func(i, j int) bool {
		a, b := es[i], es[j]
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		if a.Value != b.Value {
			return a.Value < b.Value
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Ref < b.Ref
	})
}

// selectorEntries is the index entries of one selector: one per key and
// listed value.
func selectorEntries(s policy.Selector, ref IndexRef) []IndexEntry {
	var out []IndexEntry
	for k, vs := range s {
		for _, v := range vs {
			out = append(out, IndexEntry{Label: Label{Key: k, Value: v}, IndexRef: ref})
		}
	}
	return out
}

// EffectiveChange is what one render changed in the structure, row by
// row, with the structure that results. Persisting it writes exactly the
// rows it names.
type EffectiveChange struct {
	Next *Effective
	// SetsUpserted are sets that are new or whose generation advanced;
	// their row and members are written.
	SetsUpserted []string
	SetsDeleted  []string
	// SegmentsInserted and SegmentsDeleted: a segment is never updated.
	SegmentsInserted []string
	SegmentsDeleted  []string
	// TargetsUpserted are targets whose revision advanced or that are
	// new.
	TargetsUpserted []identity.WorkloadID
	TargetsDeleted  []identity.WorkloadID
	IndexAdded      []IndexEntry
	IndexRemoved    []IndexEntry
	// The basis rows that changed.
	WorkloadsUpserted []identity.WorkloadID
	WorkloadsDeleted  []identity.WorkloadID
	AuthoredUpserted  []AuthoredKey
	AuthoredDeleted   []AuthoredKey
	// GenerationAdvanced says GenerationHigh moved.
	GenerationAdvanced bool
}

// Empty says the render changed nothing in the structure.
func (c *EffectiveChange) Empty() bool {
	return len(c.SetsUpserted)+len(c.SetsDeleted)+len(c.SegmentsInserted)+len(c.SegmentsDeleted)+
		len(c.TargetsUpserted)+len(c.TargetsDeleted)+len(c.IndexAdded)+len(c.IndexRemoved)+
		len(c.WorkloadsUpserted)+len(c.WorkloadsDeleted)+len(c.AuthoredUpserted)+len(c.AuthoredDeleted) == 0 &&
		!c.GenerationAdvanced
}

// digest is the hex SHA-256 of v's JSON serialization. encoding/json
// writes map keys sorted and struct fields in declaration order, so equal
// values serialize identically.
func digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // plain data; cannot fail
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
