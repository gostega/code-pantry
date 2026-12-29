package app

import (
	"time"

	"github.com/gostega/code-pantry/internal/digest"
	"github.com/gostega/code-pantry/internal/ledger"
)

// Changed is a copy whose bytes are not the ones the ledger recorded, found by
// looking at it. The ledger keeps what it had.
type Changed struct {
	Item, TargetID, Path string
	// Recorded and Found are checksums. Found is "" for a copy over the hash
	// limit, where the size alone gave it away.
	Recorded, Found       string
	RecordedSize, NowSize int64
}

// seen is one copy as it was just found.
type seen struct {
	at   ledger.Presence
	full string // where it is on this machine
	// assumed is set when the checksum is the recorded one, carried over because
	// the size is the same. Nothing has been read, so nothing has been proved.
	assumed bool
	git     bool
	// files is the sum of each file, when the caller has it.
	files []digest.NamedSum
	// trusted is a checksum that settles the matter when the copy has it: the
	// one declared in the inventory, or for a drive the pantry's own.
	trusted string
	// expect is the size a sound copy would have. A copy too big to read every
	// time that is some other size is not read to find that out.
	expect int64
}

// observe records a copy that was just looked at, unless its bytes have become
// something else.
//
// Looking is not a decision. A scan that took whatever it found as the new truth
// would turn a damaged file into the correct one, and place would then carry it
// onto the drives that exist to survive it. So a checksum is replaced only when
// the recorded files are provably still there with others beside them, when the
// new one is vouched for, or when a person says so with `scan -accept`.
func (p *Pantry) observe(item string, s seen) (*Changed, error) {
	now := time.Now().UTC()
	accepted := p.Accept != "" && p.Accept == item
	had, known := p.Store.PresenceAt(s.at.CID, s.at.TargetID)
	if !known || had.SHA256 == "" || s.git {
		return nil, p.Store.RecordPresence(s.at)
	}
	if s.at.SHA256 == "" {
		if s.at.SizeBytes == had.SizeBytes {
			return nil, p.Store.RecordPresence(s.at) // too big to read every time
		}
		if s.expect > 0 && s.at.SizeBytes != s.expect && !accepted {
			return p.keep(item, s.at, had)
		}
		// Another size is reason enough to read it, whatever the limit says.
		var err error
		if s.at.SHA256, err = checksumOf(s.full); err != nil {
			return nil, err
		}
	}
	switch {
	case s.at.SHA256 == had.SHA256:
		if err := p.Store.RecordPresence(s.at); err != nil || s.assumed || !had.VerifyResult.Bad() {
			return nil, err
		}
		return nil, p.Store.RecordVerification(s.at.CID, s.at.TargetID, ledger.VerifyOK, now)
	case accepted || s.at.SHA256 == s.trusted || holds(s, had.SHA256):
		if s.at.Version == "" && s.at.TargetID == p.LocalTargetID {
			s.at.Version = p.synced[s.at.CID]
		}
		if err := p.Store.RecordPresence(s.at); err != nil {
			return nil, err
		}
		return nil, p.Store.RecordVerification(s.at.CID, s.at.TargetID, ledger.VerifyOK, now)
	}
	return p.keep(item, s.at, had)
}

// keep leaves the record as it was and marks the copy as not matching it.
func (p *Pantry) keep(item string, at, had ledger.Presence) (*Changed, error) {
	c := &Changed{Item: item, TargetID: at.TargetID, Path: at.Path,
		Recorded: had.SHA256, Found: at.SHA256, RecordedSize: had.SizeBytes, NowSize: at.SizeBytes}
	// It is still there, which is all this look adds to the record.
	had.Path = at.Path
	if err := p.Store.RecordPresence(had); err != nil {
		return c, err
	}
	return c, p.Store.RecordVerification(at.CID, at.TargetID, ledger.VerifyMismatch, time.Now().UTC())
}

func holds(s seen, recorded string) bool {
	files := s.files
	if files == nil {
		var err error
		if files, err = digest.Files(s.full); err != nil {
			return false
		}
	}
	return digest.Holds(files, recorded)
}
