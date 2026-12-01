package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/amenyxia/llbox/internal/hf"
	"github.com/amenyxia/llbox/internal/models"
	"github.com/amenyxia/llbox/internal/tasks"
)

// fetchLocks serializes downloads into the same folder, so two loads of
// one model don't run two downloads over each other.
var fetchLocks sync.Map // dest → *sync.Mutex

// fetchModelFiles downloads a model's missing files from their Hugging Face
// sources (one task per repository, shown under Activity) and waits for
// them. A canceled ctx stops waiting; the download keeps going.
func (n *Node) fetchModelFiles(ctx context.Context, modelID string, missing []models.File) error {
	type group struct {
		src     models.HFSource
		include []string
	}
	var order []string
	groups := map[string]*group{}
	for _, f := range missing {
		src, err := models.ParseHFSource(f.Source)
		if err != nil {
			return err
		}
		dir := src.Dir()
		g := groups[dir]
		if g == nil {
			g = &group{src: src}
			groups[dir] = g
			order = append(order, dir)
		}
		g.include = append(g.include, src.File)
	}
	cli, ok := hf.FindCLI()
	if !ok {
		return errors.New("this model's files need downloading, but the hf command-line tool isn't installed (Files & downloads → install it)")
	}
	for _, dir := range order {
		g := groups[dir]
		dest, err := n.files.Abs(dir)
		if err != nil {
			return err
		}
		mu, _ := fetchLocks.LoadOrStore(dest, &sync.Mutex{})
		mu.(*sync.Mutex).Lock()
		err = n.fetchGroup(ctx, modelID, cli, dest, dir, g.src, g.include)
		mu.(*sync.Mutex).Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

func (n *Node) fetchGroup(ctx context.Context, modelID, cli, dest, rel string, src models.HFSource, include []string) error {
	// Another load may have fetched them meanwhile.
	var still []string
	for _, f := range include {
		if !n.fileExists(rel + "/" + f) {
			still = append(still, f)
		}
	}
	if len(still) == 0 {
		return nil
	}
	var expected int64
	if list, err := n.hfClient.Files(ctx, src.Repo, src.Revision); err == nil {
		for _, f := range list {
			for _, p := range still {
				if f.Path == p {
					expected += f.Size
				}
			}
		}
	}
	spec := hf.DownloadSpec{Repo: src.Repo, Revision: src.Revision, Include: still, Dest: dest, Expected: expected, Token: n.hfToken()}
	t := n.tasks.Start("download", "Download "+src.Repo+" for "+modelID, rel, func(run *tasks.Run) error {
		run.Logf("downloading %d file(s) from %s into %s, needed to load %s", len(still), src.Repo, rel, modelID)
		return hf.Download(run.Context(), cli, spec,
			func(line string) { run.Logf("%s", line) },
			func(p float64) { run.SetProgress(&p) })
	})
	done := make(chan struct{})
	go func() { n.tasks.Wait(t.ID); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	got, err := n.tasks.Get(context.WithoutCancel(ctx), t.ID)
	if err != nil {
		return err
	}
	if got.Status != "done" {
		return fmt.Errorf("downloading %s failed: %s", src.Repo, got.Error)
	}
	return nil
}

func (n *Node) fileExists(rel string) bool {
	p, err := n.files.Abs(rel)
	if err != nil {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
