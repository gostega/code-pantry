package render

import (
	"fmt"
	"html/template"
	"io"
	"sort"
	"time"

	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
)

// Version is the code-pantry version stamped into the pages this build writes,
// so a page found on a drive can say what made it. Set from main at startup;
// "dev" for a build outside the release path (house conventions §1 — never a
// literal in source).
var Version = "dev"

// SetVersion records the running build's version for pages rendered from here.
func SetVersion(v string) {
	if v != "" {
		Version = v
	}
}

// HTML writes the static index.
//
// This is the SURVIVAL surface (spec.md §9). It has the hardest constraint in
// the program: it must be one self-contained file that opens from the drive on a
// machine with no code-pantry binary, no server, and no internet. So everything
// is inlined — no external stylesheet, no font, no script, no image. If you are
// tempted to add a CDN link here, the file has stopped doing its job.
//
// The page names the build that wrote it for the same reason the marker does: it
// is read off a drive with nothing else plugged in, and "which build produced
// this?" then has no other way to be answered.
func HTML(w io.Writer, rows []ledger.Row, sum ledger.Summary, generation int) error {
	sorted := append([]ledger.Row(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Recoverability.Disposability() != b.Recoverability.Disposability() {
			return a.Recoverability.Disposability() > b.Recoverability.Disposability()
		}
		return a.Size() > b.Size()
	})

	type viewRow struct {
		Name, Kind, Class, Rec, Action, Size, Where, Notes string
		Tone                                               string
	}
	type view struct {
		Generated  string
		Version    string
		Generation int
		Items      int
		Total      string
		Unknown    ledger.Bucket
		UnknownFmt string
		Protected  ledger.Bucket
		ProtectFmt string
		NoCopy     int
		Rows       []viewRow
		ByRec      []struct {
			Label, Size string
			Count       int
		}
	}

	v := view{
		Generated:  time.Now().Format("2006-01-02 15:04"),
		Version:    Version,
		Generation: generation,
		Items:      sum.TotalItems,
		Total:      Bytes(sum.TotalBytes),
		Unknown:    sum.UnknownRecoverability,
		UnknownFmt: Bytes(sum.UnknownRecoverability.Bytes),
		Protected:  sum.Protected,
		ProtectFmt: Bytes(sum.Protected.Bytes),
		NoCopy:     sum.NoCopyAnywhere,
	}
	for _, b := range sum.ByRecoverability {
		if b.Count == 0 {
			continue
		}
		v.ByRec = append(v.ByRec, struct {
			Label, Size string
			Count       int
		}{b.Label, Bytes(b.Bytes), b.Count})
	}
	for _, r := range sorted {
		v.Rows = append(v.Rows, viewRow{
			Name: r.Name, Kind: string(r.Kind), Class: string(r.StorageClass),
			Rec: string(r.Recoverability), Action: action(r.Recoverability),
			Size: Bytes(r.Size()), Where: where(r), Notes: r.Notes,
			Tone: tone(r.Recoverability),
		})
	}
	return indexTmpl.Execute(w, v)
}

func tone(r model.Recoverability) string {
	switch r {
	case model.NotRecoverable:
		return "protect"
	case model.RecoverabilityUnknown:
		return "investigate"
	case model.FullyRecoverable:
		return "disposable"
	default:
		return "keep"
	}
}

var indexTmpl = template.Must(template.New("index").Funcs(template.FuncMap{
	"pct": func(part, whole int64) string {
		if whole == 0 {
			return "0"
		}
		return fmt.Sprintf("%.0f", float64(part)/float64(whole)*100)
	},
}).Parse(`<!doctype html>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>code-pantry</title>
<style>
  /* Everything inlined on purpose: this file must open from the drive with no
     network, no server and no code-pantry binary. */
  :root{
    --bg:#fbfaf7; --panel:#fff; --ink:#1a1917; --muted:#6b6862; --line:#e5e1d8;
    --protect:#a4341f; --investigate:#8a6410; --keep:#3f5a4a; --disposable:#8a8780;
  }
  @media (prefers-color-scheme:dark){
    :root{ --bg:#16151a; --panel:#1e1d23; --ink:#eceaf0; --muted:#9a97a3;
           --line:#2f2d36; --protect:#e08a72; --investigate:#d4ab5e;
           --keep:#8fbaa0; --disposable:#75727c; }
  }
  *{box-sizing:border-box}
  body{margin:0;background:var(--bg);color:var(--ink);
       font:15px/1.55 ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;
       padding:2rem 1.25rem 4rem}
  .wrap{max-width:64rem;margin:0 auto}
  h1{font-size:1.5rem;margin:0 0 .15rem;letter-spacing:-.01em}
  .sub{color:var(--muted);font-size:.85rem;margin-bottom:1.75rem}
  .cards{display:grid;gap:.75rem;grid-template-columns:repeat(auto-fit,minmax(15rem,1fr));margin-bottom:1.5rem}
  .card{background:var(--panel);border:1px solid var(--line);border-radius:.6rem;padding:1rem 1.1rem}
  .card .n{font-size:1.7rem;font-weight:650;letter-spacing:-.02em;line-height:1.1}
  .card .l{color:var(--muted);font-size:.78rem;text-transform:uppercase;letter-spacing:.06em;margin-top:.3rem}
  .card .why{font-size:.8rem;color:var(--muted);margin-top:.5rem;line-height:1.45}
  .card.investigate .n{color:var(--investigate)}
  .card.protect .n{color:var(--protect)}
  .bars{background:var(--panel);border:1px solid var(--line);border-radius:.6rem;
        padding:1rem 1.1rem;margin-bottom:1.5rem}
  .bar{display:grid;grid-template-columns:1fr auto;gap:.5rem;align-items:baseline;
       font-size:.85rem;padding:.3rem 0}
  .bar .t{color:var(--muted)}
  .bar .track{grid-column:1/-1;height:5px;background:var(--line);border-radius:3px;overflow:hidden}
  .bar .fill{height:100%;background:var(--keep)}
  .scroll{overflow-x:auto;background:var(--panel);border:1px solid var(--line);border-radius:.6rem}
  table{border-collapse:collapse;width:100%;font-size:.85rem;min-width:44rem}
  th{text-align:left;font-weight:600;font-size:.72rem;text-transform:uppercase;
     letter-spacing:.06em;color:var(--muted);padding:.75rem .9rem;border-bottom:1px solid var(--line)}
  td{padding:.6rem .9rem;border-bottom:1px solid var(--line);vertical-align:top}
  tr:last-child td{border-bottom:0}
  td.num{text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}
  .tag{font-size:.68rem;font-weight:700;letter-spacing:.05em;padding:.15rem .45rem;
       border-radius:.25rem;border:1px solid currentColor;white-space:nowrap}
  .protect .tag,.tag.protect{color:var(--protect)}
  .investigate .tag,.tag.investigate{color:var(--investigate)}
  .keep .tag,.tag.keep{color:var(--keep)}
  .disposable .tag,.tag.disposable{color:var(--disposable)}
  .nm{font-weight:600}
  .meta{color:var(--muted);font-size:.78rem}
  .note{color:var(--muted);font-size:.78rem;margin-top:.25rem;max-width:32rem}
  footer{margin-top:2rem;color:var(--muted);font-size:.78rem;line-height:1.6}
  .warn{background:var(--panel);border:1px solid var(--investigate);border-radius:.6rem;
        padding:.8rem 1.1rem;margin-bottom:1.5rem;font-size:.85rem}
</style>
<div class="wrap">
  <h1>code-pantry</h1>
  <div class="sub">{{.Items}} items · {{.Total}} tracked · generated {{.Generated}} by code-pantry {{.Version}} · ledger generation {{.Generation}}</div>

  <div class="cards">
    <div class="card investigate">
      <div class="n">{{.UnknownFmt}}</div>
      <div class="l">unknown recoverability</div>
      <div class="why">Space committed without anyone deciding whether it could be replaced. Decide these before you need to.</div>
    </div>
    <div class="card protect">
      <div class="n">{{.ProtectFmt}}</div>
      <div class="l">cannot be remade</div>
      <div class="why">{{.Protected.Count}} item(s) with no rebuild path. If upstream vanishes, this is all there is.</div>
    </div>
    <div class="card">
      <div class="n">{{.Total}}</div>
      <div class="l">total on the shelf</div>
      <div class="why">Largest known copy of each item. Replicas on other media are separate costs on separate disks.</div>
    </div>
  </div>

  {{if .NoCopy}}<div class="warn"><strong>{{.NoCopy}} item(s) in the inventory have no copy on any medium.</strong>
  They are wanted, not held — nothing has been lost, but nothing has been fetched either.</div>{{end}}

  <div class="bars">
    {{range .ByRec}}
    <div class="bar"><span class="t">{{.Label}}</span><span>{{.Count}} · {{.Size}}</span></div>
    {{end}}
  </div>

  <div class="scroll">
  <table>
    <thead><tr><th>Action</th><th>Item</th><th class="num">Size</th><th>Where</th></tr></thead>
    <tbody>
    {{range .Rows}}
      <tr class="{{.Tone}}">
        <td><span class="tag {{.Tone}}">{{.Action}}</span></td>
        <td><div class="nm">{{.Name}}</div>
            <div class="meta">{{.Kind}} · {{.Class}} · {{.Rec}}</div>
            {{if .Notes}}<div class="note">{{.Notes}}</div>{{end}}</td>
        <td class="num">{{.Size}}</td>
        <td class="meta">{{.Where}}</td>
      </tr>
    {{end}}
    </tbody>
  </table>
  </div>

  <footer>
    <p><strong>If you have to free space</strong>, work down the list from DISPOSABLE.
    Never delete anything marked INVESTIGATE before looking at it — “unknown” means
    nobody has decided yet, not that it is unimportant.</p>
    <p>This page is self-contained. It needs no internet connection, no server, and no
    code-pantry binary. Copy it anywhere and it still works.</p>
  </footer>
</div>
`))
