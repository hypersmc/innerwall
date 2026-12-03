package nft

import (
	"encoding/json"
	"errors"
	"fmt"
)

// The read-back parses `nft -j` output: a top-level object whose
// "nftables" array holds one single-key object per kernel object.

// ErrUnreadableListing is returned when nft's JSON output does not have
// the shape the read-back expects.
var ErrUnreadableListing = errors.New("nft: unreadable listing")

func objects(out []byte) ([]map[string]json.RawMessage, error) {
	var doc struct {
		Nftables []map[string]json.RawMessage `json:"nftables"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreadableListing, err)
	}
	return doc.Nftables, nil
}

// parseTablesJSON reads `nft -j list tables inet` for the owned table:
// whether it is there, and its comment, which is the layout marker.
func parseTablesJSON(out []byte, table string) (Installed, error) {
	objs, err := objects(out)
	if err != nil {
		return Installed{}, err
	}
	for _, o := range objs {
		raw, ok := o["table"]
		if !ok {
			continue
		}
		var t struct {
			Family  string `json:"family"`
			Name    string `json:"name"`
			Comment string `json:"comment"`
		}
		if err := json.Unmarshal(raw, &t); err != nil {
			return Installed{}, fmt.Errorf("%w: table: %w", ErrUnreadableListing, err)
		}
		if t.Family == "inet" && t.Name == table {
			return Installed{Present: true, Layout: t.Comment}, nil
		}
	}
	return Installed{}, nil
}

// parseChainsJSON reads `nft -j list chains inet` for the names of the
// chains in the owned table.
func parseChainsJSON(out []byte, table string) ([]string, error) {
	objs, err := objects(out)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, o := range objs {
		raw, ok := o["chain"]
		if !ok {
			continue
		}
		var c struct {
			Family string `json:"family"`
			Table  string `json:"table"`
			Name   string `json:"name"`
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("%w: chain: %w", ErrUnreadableListing, err)
		}
		if c.Family == "inet" && c.Table == table {
			names = append(names, c.Name)
		}
	}
	return names, nil
}

// parseGenerationsJSON reads `nft -j list map` of the generation map: each
// entry is a key of four 32-bit words, the set id, and a value of two, the
// generation (GenerationMap).
func parseGenerationsJSON(out []byte) (map[string]uint64, error) {
	objs, err := objects(out)
	if err != nil {
		return nil, err
	}
	gens := map[string]uint64{}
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
		if m.Name != GenerationMap {
			continue
		}
		for _, e := range m.Elem {
			var pair []struct {
				Concat []uint32 `json:"concat"`
			}
			if err := json.Unmarshal(e, &pair); err != nil || len(pair) != 2 || len(pair[0].Concat) != 4 || len(pair[1].Concat) != 2 {
				return nil, fmt.Errorf("%w: generation map entry %s", ErrUnreadableListing, e)
			}
			k := pair[0].Concat
			id := fmt.Sprintf("%08x%08x%08x%08x", k[0], k[1], k[2], k[3])
			gens[id] = uint64(pair[1].Concat[0])<<32 | uint64(pair[1].Concat[1])
		}
	}
	return gens, nil
}
