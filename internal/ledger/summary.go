package ledger

import "github.com/gostega/code-pantry/internal/model"

// Bucket is one line of the summary.
type Bucket struct {
	Label string
	Count int
	Bytes int64
}

// Summary is what `status` leads with.
//
// Q7 named the headline number, and it is not the size of the archive:
//
//	"If you suddenly have to reduce the archive by 2 TB, you immediately know
//	 which assets require investigation before you start deleting things."
//
// So UnknownRecoverability is the figure that matters most, and the renderers
// give it the top slot.
type Summary struct {
	ByClassification []Bucket
	ByRecoverability []Bucket

	TotalItems int
	TotalBytes int64

	// UnknownRecoverability is the headline: space you have committed without
	// having decided whether you could ever get it back.
	UnknownRecoverability Bucket

	// Protected is what must survive a squeeze.
	Protected Bucket

	// NoCopyAnywhere counts items the inventory asks for that have never been
	// seen on any medium — wanted, not held. Distinct from PRESENT-ELSEWHERE.
	NoCopyAnywhere int
}

// Size returns the largest known copy of a row, which is the honest figure for
// how much space the item costs: replicas on other media are separate costs on
// separate disks, not multiples of this one.
func (r Row) Size() int64 {
	var max int64
	for _, c := range r.Copies {
		if c.SizeBytes > max {
			max = c.SizeBytes
		}
	}
	return max
}

// Summarise computes the status figures.
func Summarise(rows []Row) Summary {
	s := Summary{TotalItems: len(rows)}

	classCount := map[model.Classification]*Bucket{}
	recCount := map[model.Recoverability]*Bucket{}

	for _, r := range rows {
		size := r.Size()
		s.TotalBytes += size

		if !r.PresentSomewhere() {
			s.NoCopyAnywhere++
		}
		if _, ok := classCount[r.Classification]; !ok {
			classCount[r.Classification] = &Bucket{Label: string(r.Classification)}
		}
		classCount[r.Classification].Count++
		classCount[r.Classification].Bytes += size

		if _, ok := recCount[r.Recoverability]; !ok {
			recCount[r.Recoverability] = &Bucket{Label: string(r.Recoverability)}
		}
		recCount[r.Recoverability].Count++
		recCount[r.Recoverability].Bytes += size
	}

	// Fixed order, so the report reads the same every time and a reader can
	// find the line they want without scanning.
	for _, c := range []model.Classification{model.Managed, model.Unreviewed, model.Ignored} {
		if b, ok := classCount[c]; ok {
			s.ByClassification = append(s.ByClassification, *b)
		} else {
			s.ByClassification = append(s.ByClassification, Bucket{Label: string(c)})
		}
	}
	for _, r := range model.Recoverabilities {
		if b, ok := recCount[r]; ok {
			s.ByRecoverability = append(s.ByRecoverability, *b)
		} else {
			s.ByRecoverability = append(s.ByRecoverability, Bucket{Label: string(r)})
		}
	}
	if b, ok := recCount[model.RecoverabilityUnknown]; ok {
		s.UnknownRecoverability = *b
	}
	s.UnknownRecoverability.Label = "unknown recoverability"
	if b, ok := recCount[model.NotRecoverable]; ok {
		s.Protected = *b
	}
	s.Protected.Label = "protected — cannot be remade"
	return s
}
