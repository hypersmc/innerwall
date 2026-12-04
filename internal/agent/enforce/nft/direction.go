package nft

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
)

// The direction map records, per direction, which structure the owned
// table enforces: the desired revision activated, its mode, and the
// instant of that activation (ADR-0024 decision 6). It is written in the
// same transaction as the activation it describes, so after a crash the
// agent reads what the kernel enforces from the kernel, never from its
// memory of what it meant to do. Only the desired-state path writes it;
// the per-workload policy path neither writes nor reads it.

// DirectionMap is the map in the owned table that records each direction's
// activation. Its key is the direction's number (innerwallv1.Direction) as
// one 32-bit word, and its value five: the revision's 64 bits high then
// low, the mode's number, and the activation instant's Unix nanoseconds
// high then low. `nft list` prints an entry as
// `0x00000001 : 0x00000000 . 0x00000007 . 0x00000003 . 0x… . 0x…`, which
// reads back to inbound at revision 7, enforced.
const DirectionMap = "directions"

// directionMapType is the map's declared type, in the integer type the
// generation map uses for the same reason.
const directionMapType = "mark : mark . mark . mark . mark . mark"

// ApplyRecord is an apply in which only the direction map changed (a new revision whose chain
// and sets the kernel already holds, such as a raised barrier); no set and
// no chain was touched.
const ApplyRecord ApplyKind = "record"

// DirectionRecord is one direction's entry in the direction map.
type DirectionRecord struct {
	Revision    uint64
	Mode        innerwallv1.EnforcementMode
	ActivatedAt time.Time
}

// directionKey renders a direction as the direction map's key.
func directionKey(d innerwallv1.Direction) string {
	return fmt.Sprintf("0x%08x", uint32(d)) //nolint:gosec // an enum number
}

// directionValue renders a record as the direction map's value.
func directionValue(r DirectionRecord) string {
	at := uint64(r.ActivatedAt.UnixNano()) //nolint:gosec // the instant's bits, read back the same way
	return fmt.Sprintf("0x%08x . 0x%08x . 0x%08x . 0x%08x . 0x%08x",
		uint32(r.Revision>>32), uint32(r.Revision), uint32(r.Mode), uint32(at>>32), uint32(at)) //nolint:gosec // halves by construction
}

// parseDirectionsJSON reads `nft -j list map` of the direction map.
func parseDirectionsJSON(out []byte) (map[uint32]DirectionRecord, error) {
	objs, err := objects(out)
	if err != nil {
		return nil, err
	}
	recs := map[uint32]DirectionRecord{}
	for _, o := range objs {
		raw, ok := o["map"]
		if !ok {
			continue
		}
		var m struct {
			Name string            `json:"name"`
			Elem []json.RawMessage `json:"elem"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("%w: map: %w", ErrUnreadableListing, err)
		}
		if m.Name != DirectionMap {
			continue
		}
		for _, e := range m.Elem {
			var pair []json.RawMessage
			if err := json.Unmarshal(e, &pair); err != nil || len(pair) != 2 {
				return nil, fmt.Errorf("%w: direction map entry %s", ErrUnreadableListing, e)
			}
			var key uint32
			var val struct {
				Concat []uint32 `json:"concat"`
			}
			if err := json.Unmarshal(pair[0], &key); err != nil {
				return nil, fmt.Errorf("%w: direction map key %s", ErrUnreadableListing, pair[0])
			}
			if err := json.Unmarshal(pair[1], &val); err != nil || len(val.Concat) != 5 {
				return nil, fmt.Errorf("%w: direction map value %s", ErrUnreadableListing, pair[1])
			}
			c := val.Concat
			at := int64(uint64(c[3])<<32 | uint64(c[4])) //nolint:gosec // the bits written by directionValue
			recs[key] = DirectionRecord{
				Revision:    uint64(c[0])<<32 | uint64(c[1]),
				Mode:        innerwallv1.EnforcementMode(c[2]), //nolint:gosec // an enum number
				ActivatedAt: time.Unix(0, at).UTC(),
			}
		}
	}
	return recs, nil
}

// PlanActivation is Plan for the desired-state path: the one transaction
// that moves the kernel to desired and records rec as direction's entry
// in the direction map, in that same transaction. The map is declared in
// the transaction when the table lacks it (a table built whole, or one the
// per-workload policy path built), which leaves every other object as it
// was.
//
// The entry is written when the kernel's differs in revision or mode, or
// is absent; rec.ActivatedAt is the instant written, and an entry already
// holding rec's revision and mode keeps the instant it has. A change that
// leaves the chain and sets as they are and only moves the entry is
// ApplyRecord.
func PlanActivation(desired *Inbound, direction innerwallv1.Direction, rec DirectionRecord, installed Installed, prev *Inbound, opts Options) (ApplyKind, string, error) {
	kind, script, err := Plan(desired, installed, prev, opts)
	if err != nil {
		return ApplyNone, "", err
	}
	table := opts.table()
	held, has := DirectionRecord{}, false
	if kind != ApplyFull && installed.HasDirections {
		held, has = installed.Directions[uint32(direction)] //nolint:gosec // an enum number
	}
	if has && held.Revision == rec.Revision && held.Mode == rec.Mode {
		return kind, script, nil
	}
	var b strings.Builder
	b.WriteString(script)
	fmt.Fprintf(&b, "add map inet %s %s { type %s; }\n", table, DirectionMap, directionMapType)
	if has {
		fmt.Fprintf(&b, "delete element inet %s %s { %s }\n", table, DirectionMap, directionKey(direction))
	}
	fmt.Fprintf(&b, "add element inet %s %s { %s : %s }\n", table, DirectionMap, directionKey(direction), directionValue(rec))
	if kind == ApplyUnchanged {
		kind = ApplyRecord
	}
	return kind, b.String(), nil
}
