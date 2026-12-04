package reconcile

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/innerwall-dev/innerwall/internal/agent/enforce"
)

// FormatVersion is the format of the persisted desired state this agent
// writes and reads. Format 1 is the per-workload policy file of the
// earlier release (magic `innerwall-policy-v1`, EarlierPolicyFileName),
// which this agent recognizes and never reads; desired state per target is
// format 2.
const FormatVersion = 2

// The file starts with a magic line naming its format, so a file of
// another format is told apart from a damaged one before its checksum is
// read.
var (
	magicLine   = regexp.MustCompile(`^innerwall-(desired|policy)-v([0-9]{1,9})\n`)
	currentLine = []byte("innerwall-desired-v" + strconv.Itoa(FormatVersion) + "\n")
)

// Errors a load reports. Each loads nothing: the caller leaves the kernel
// as it is and reports it (ADR-0024 decision 8).
var (
	// ErrCorrupt: the file is not persisted desired state, or its checksum
	// or content does not verify.
	ErrCorrupt = errors.New("reconcile: persisted desired state is corrupt")
	// ErrNewerFormat: the file was written by an agent of a newer format.
	ErrNewerFormat = errors.New("reconcile: persisted desired state is of a newer format")
	// ErrEarlierFormat: the file is of an earlier format, which this agent
	// does not read.
	ErrEarlierFormat = errors.New("reconcile: persisted desired state is of an earlier format")
)

// File is one target's persisted desired state in the agent's state
// directory, beside the mark allocation.
type File struct {
	Path string
}

// EarlierPolicyFileName is the file in the agent state directory where the
// earlier release persisted the host's per-workload policy (format 1).
const EarlierPolicyFileName = "policy.bin"

// EarlierPolicyPath returns the earlier release's policy file in stateDir.
func EarlierPolicyPath(stateDir string) string {
	return filepath.Join(stateDir, EarlierPolicyFileName)
}

// FilePath returns the path of target's desired state in stateDir.
func FilePath(stateDir, target string) string {
	return filepath.Join(stateDir, "desired-"+target+".bin")
}

// Save writes h durably (enforce.WriteDurable): the magic line, the
// state's JSON serialization, and a SHA-256 of that serialization.
func (f File) Save(h *Held) error {
	body, err := json.Marshal(h)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	data := make([]byte, 0, len(currentLine)+len(body)+len(sum))
	data = append(data, currentLine...)
	data = append(data, body...)
	data = append(data, sum[:]...)
	return enforce.WriteDurable(f.Path, data)
}

// Exists reports whether a file is at the path, whatever it holds.
func (f File) Exists() bool {
	_, err := os.Lstat(f.Path)
	return err == nil
}

// Load reads the persisted state. It returns nil, nil when no file exists,
// and ErrCorrupt, ErrNewerFormat or ErrEarlierFormat when one exists and
// is not desired state of this format.
func (f File) Load() (*Held, error) {
	data, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reconcile: reading %s: %w", f.Path, err)
	}
	m := magicLine.FindSubmatch(data)
	if m == nil {
		return nil, fmt.Errorf("%w: %s: no magic line", ErrCorrupt, f.Path)
	}
	version := 1
	if string(m[1]) == "desired" {
		version, _ = strconv.Atoi(string(m[2]))
	}
	switch {
	case version > FormatVersion:
		return nil, fmt.Errorf("%w: %s is format %d and this agent reads format %d", ErrNewerFormat, f.Path, version, FormatVersion)
	case version < FormatVersion:
		return nil, fmt.Errorf("%w: %s is format %d and this agent reads format %d", ErrEarlierFormat, f.Path, version, FormatVersion)
	}
	rest := data[len(m[0]):]
	if len(rest) < sha256.Size {
		return nil, fmt.Errorf("%w: %s: truncated", ErrCorrupt, f.Path)
	}
	body := rest[:len(rest)-sha256.Size]
	if sum := sha256.Sum256(body); !bytes.Equal(sum[:], rest[len(rest)-sha256.Size:]) {
		return nil, fmt.Errorf("%w: %s: checksum mismatch", ErrCorrupt, f.Path)
	}
	var h Held
	if err := json.Unmarshal(body, &h); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrCorrupt, f.Path, err)
	}
	if err := h.check(); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrCorrupt, f.Path, err)
	}
	if h.Segments == nil {
		h.Segments = map[string]*Segment{}
	}
	if h.Sets == nil {
		h.Sets = map[string]*Set{}
	}
	return &h, nil
}

// Remove deletes the file; a missing file is not an error. The directory
// is synced, so the removal survives a crash.
func (f File) Remove() error {
	if err := os.Remove(f.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reconcile: removing %s: %w", f.Path, err)
	}
	d, err := os.Open(filepath.Dir(f.Path))
	if err != nil {
		return nil //nolint:nilerr // no directory, nothing to sync
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

// check validates a loaded state as strictly as one received from the
// wire, so nothing malformed reaches the applier from disk either.
func (h *Held) check() error {
	if h.Desired == nil {
		return errors.New("no desired state")
	}
	for _, d := range []*Direction{h.Desired, h.Active} {
		if d == nil {
			continue
		}
		if d.Revision == 0 {
			return errors.New("revision 0")
		}
		for id := range d.Barrier {
			if !validSetID(id) {
				return fmt.Errorf("barrier names set id %q", id)
			}
		}
	}
	for id, s := range h.Segments {
		if s == nil || s.ID != id || checkSegmentID(id) != nil {
			return fmt.Errorf("segment %q", id)
		}
		for _, r := range s.Rules {
			for _, sid := range r.Sets {
				if !validSetID(sid) {
					return fmt.Errorf("segment %s references set id %q", id, sid)
				}
			}
		}
	}
	for id, s := range h.Sets {
		if s == nil || s.ID != id || !validSetID(id) || s.Generation == 0 {
			return fmt.Errorf("set %q", id)
		}
		if err := checkSetKind(id, s.Element, s.Reach); err != nil {
			return err
		}
		for _, m := range s.Members {
			if c, err := canonicalMember(s.Element, m); err != nil || c != m {
				return fmt.Errorf("set %s member %q", id, m)
			}
		}
	}
	return nil
}
