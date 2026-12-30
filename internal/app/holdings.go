package app

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gostega/code-pantry/internal/digest"
	"github.com/gostega/code-pantry/internal/ledger"
	"github.com/gostega/code-pantry/internal/model"
	"github.com/gostega/code-pantry/internal/render"
	"github.com/gostega/code-pantry/internal/target"
)

// maxNamed is how many of an item's files its entry in a catalogue names. Past
// that the folder is the useful answer, and a dataset of forty thousand tiles
// must not turn the page into a list of them.
const maxNamed = 20

// here describes the medium a catalogue is being written to, for the person who
// will be holding it: what is on it, under which names, and how current it is.
func (p *Pantry) here(id string, rows []ledger.Row, host string) (render.Here, error) {
	h := render.Here{ID: id, PantryID: p.LocalTargetID, Names: map[string]string{}, Files: map[string]render.Holding{}}
	views, err := p.Targets()
	if err != nil {
		return h, err
	}
	var marker *target.Marker
	for _, v := range views {
		name := v.ID
		if v.Label != "" {
			name = v.Label + " (" + v.ID + ")"
		}
		if v.ID == p.LocalTargetID {
			// Its id is usually "local", which means nothing to somebody who is
			// not sitting at it.
			name = "the pantry"
			if host != "" {
				name += " (on " + host + ")"
			}
		}
		h.Names[v.ID] = name
		if v.ID == id {
			marker, h.Filled = v.Marker, v.FilledAt
		}
	}
	h.Name = h.Names[id]
	h.Pantry = id == p.LocalTargetID

	// A medium is read through an os.Root: a link on it must not put the names of
	// this machine's files into a catalogue that is about to leave with it.
	var medium fs.FS
	if !h.Pantry && marker != nil {
		root, err := os.OpenRoot(marker.Root)
		if err != nil {
			return h, err
		}
		defer root.Close()
		medium = root.FS()
	}
	for _, r := range rows {
		for _, c := range r.Copies {
			if c.TargetID != id || c.Path == "" {
				continue
			}
			if medium != nil {
				h.Files[r.CID] = holdingIn(medium, filepath.ToSlash(c.Path))
			} else if at, _, ok := p.shelfCopy(Want{CID: r.CID, RelPath: c.Path}); ok && h.Pantry {
				h.Files[r.CID] = holdingIn(os.DirFS(filepath.Dir(at)), filepath.Base(at))
			}
		}
	}

	if !h.Pantry && marker != nil {
		pl, err := p.Plan()
		if err != nil {
			return h, err
		}
		for _, w := range pl.Wants {
			if w.TargetID == id && !w.Held {
				h.Missing = append(h.Missing, w.Item)
			}
		}
	}
	return h, nil
}

// holdingIn names the files at one item's path. A file that cannot be read is
// left out: this is a description, and the item's row stands without it.
func holdingIn(fsys fs.FS, at string) render.Holding {
	var h render.Holding
	fi, err := fs.Stat(fsys, at)
	if err != nil {
		return h
	}
	if !fi.IsDir() {
		return render.Holding{Single: true}
	}
	_, noHead := fs.Stat(fsys, path.Join(at, "HEAD"))
	_, noObjects := fs.Stat(fsys, path.Join(at, "objects"))
	if noHead == nil && noObjects == nil {
		return render.Holding{Git: true}
	}
	fs.WalkDir(fsys, at, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || digest.IsPartial(p) || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if len(h.Files) == maxNamed {
			h.More++
			return nil
		}
		f := render.File{Name: strings.TrimPrefix(p, at+"/")}
		if info, err := d.Info(); err == nil {
			f.Size = model.Bytes(info.Size())
		}
		h.Files = append(h.Files, f)
		return nil
	})
	return h
}

func hostname() string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}
	return host
}
