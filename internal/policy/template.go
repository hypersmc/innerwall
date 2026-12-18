package policy

import (
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Template is controller-side draft intent. It is not a rendered policy
// and must never be passed directly to the desired-state publisher.
type Template struct {
	ID          uuid.UUID
	Name        string
	Description string
	RulesetIDs  []uuid.UUID
	WorkloadIDs []uuid.UUID
	DraftRules  []DraftFlowRule
	Version     int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// DraftFlowRule pins a proposed connection to a workload ID and a single
// observed remote address. It has no compiled or published representation.
type DraftFlowRule struct {
	ID         uuid.UUID `json:"id"`
	WorkloadID uuid.UUID `json:"workload_id"`
	Direction  string    `json:"direction"`
	Action     string    `json:"action"`
	RemoteCIDR string    `json:"remote_cidr"`
	Protocol   string    `json:"protocol"`
	Port       int       `json:"port"`
}

// NormalizeDraftRules copies the collection before assigning identities and
// canonicalizing host prefixes. An omitted collection remains nil on update.
func NormalizeDraftRules(rules []DraftFlowRule) ([]DraftFlowRule, error) {
	if rules == nil {
		return nil, nil
	}
	if len(rules) > 200 {
		return nil, ErrInvalidTemplate
	}
	out := append([]DraftFlowRule{}, rules...)
	for i := range out {
		r := &out[i]
		if r.ID == uuid.Nil {
			r.ID = uuid.New()
		}
		prefix, err := netip.ParsePrefix(r.RemoteCIDR)
		if err != nil || prefix.Bits() != prefix.Addr().BitLen() || prefix.Addr().Is4In6() {
			return nil, ErrInvalidTemplate
		}
		r.RemoteCIDR = prefix.String()
	}
	return out, nil
}

var (
	ErrTemplateUnknown = errors.New("policy: template does not exist")
	ErrInvalidTemplate = errors.New("policy: invalid template")
)

// ValidateTemplate checks draft structure, not policy admission or deployment.
// Reference existence must be checked transactionally by persistence.
func ValidateTemplate(t *Template) error {
	if t == nil || t.ID == uuid.Nil || strings.TrimSpace(t.Name) == "" {
		return ErrInvalidTemplate
	}
	for _, ids := range [][]uuid.UUID{t.RulesetIDs, t.WorkloadIDs} {
		seen := make(map[uuid.UUID]bool, len(ids))
		for _, id := range ids {
			if id == uuid.Nil || seen[id] {
				return ErrInvalidTemplate
			}
			seen[id] = true
		}
	}
	if len(t.DraftRules) > 200 {
		return ErrInvalidTemplate
	}
	seen := make(map[uuid.UUID]bool, len(t.DraftRules))
	for _, r := range t.DraftRules {
		if r.ID == uuid.Nil || seen[r.ID] || r.WorkloadID == uuid.Nil ||
			(r.Direction != "inbound" && r.Direction != "outbound") ||
			(r.Action != "allow" && r.Action != "block") {
			return ErrInvalidTemplate
		}
		seen[r.ID] = true
		prefix, err := netip.ParsePrefix(r.RemoteCIDR)
		if err != nil || prefix.Bits() != prefix.Addr().BitLen() || prefix.Addr().Is4In6() {
			return ErrInvalidTemplate
		}
		switch r.Protocol {
		case "tcp", "udp":
			if r.Port < 1 || r.Port > 65535 {
				return ErrInvalidTemplate
			}
		case "icmp":
			if r.Port != 0 {
				return ErrInvalidTemplate
			}
		default:
			return ErrInvalidTemplate
		}
	}
	return nil
}
