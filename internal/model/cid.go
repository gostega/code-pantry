package model

import (
	"crypto/rand"
	"errors"
	"strings"
	"time"
)

// A cid is a ULID: 48 bits of millisecond timestamp followed by 80 bits of
// randomness, rendered as 26 characters of Crockford base32.
//
// ADR-0008: a cid is assigned once, at first sight, and is stable across
// renames, moves, reclassification and export. It is never regenerated. That
// is what lets an item stay identifiable after it has been renamed, moved to a
// different drive, or exported to ITApp.
//
// ULID over UUIDv4 because it sorts by creation time, which makes a ledger
// ordered by cid also ordered by when things entered the pantry — useful when
// reading the plain-text mirror by eye (ADR-0002).
//
// Implemented here rather than pulled in as a dependency: it is thirty lines,
// and ADR-0001 wants the dependency tree small enough to audit.

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// cidLen is the encoded length of a ULID. 128 bits at 5 bits per character.
const cidLen = 26

// NewCID mints a cid for something being seen for the first time.
func NewCID() string { return newCIDAt(time.Now()) }

func newCIDAt(t time.Time) string {
	var b [16]byte
	ms := uint64(t.UnixMilli())
	// 48-bit big-endian timestamp.
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	if _, err := rand.Read(b[6:]); err != nil {
		// crypto/rand does not fail on any platform we target, and a cid that
		// is not unique is worse than a crash: it would silently merge two
		// distinct items in the ledger.
		panic("code-pantry: no entropy available for cid: " + err.Error())
	}
	return encodeCID(b)
}

// encodeCID renders 128 bits as 26 Crockford base32 characters, most
// significant bits first. 26*5 = 130, so the first character carries only the
// top 2 bits and is always in 0-7.
func encodeCID(b [16]byte) string {
	out := make([]byte, cidLen)
	// Walk from the least significant end, pulling 5 bits at a time out of a
	// rolling window, which avoids having to special-case byte boundaries.
	var carry uint16
	var bits uint
	i := cidLen - 1
	for j := 15; j >= 0; j-- {
		carry |= uint16(b[j]) << bits
		bits += 8
		for bits >= 5 {
			out[i] = crockford[carry&0x1f]
			carry >>= 5
			bits -= 5
			i--
		}
	}
	if bits > 0 && i >= 0 {
		out[i] = crockford[carry&0x1f]
		i--
	}
	for ; i >= 0; i-- {
		out[i] = '0'
	}
	return string(out)
}

var errBadCID = errors.New("not a valid cid")

// ValidCID reports whether s is well-formed. Used when loading a cid written by
// a human or by another tool — an item arriving from ITApp carries one, and a
// malformed cid must be rejected rather than silently reassigned, or ADR-0008's
// stability guarantee is worthless.
func ValidCID(s string) error {
	if len(s) != cidLen {
		return errBadCID
	}
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(crockford, s[i]) < 0 {
			return errBadCID
		}
	}
	return nil
}
