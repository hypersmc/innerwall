package policy

import (
	"errors"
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
	Version     int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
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
	return nil
}
