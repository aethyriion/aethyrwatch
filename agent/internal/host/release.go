package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Label is the image label that says what the image is and needs (scripts/release makes it; see PROTOCOL.md, "Images").
const Label = "gg.aethyrwatch.release"

// Release is the part of the label the agent acts on.
type Release struct {
	Schema  int    `json:"schema"`
	Version string `json:"version"`
	Pack    struct {
		SHA256 string `json:"sha256"` // the published pack made for this version
		Needs  Needs  `json:"needs"`
	} `json:"pack"`
}

// Needs is what the server's code reads of a data pack. A zero value means that the image does not say.
type Needs struct {
	Format     int    `json:"format"`
	Decoders   []int  `json:"decoders"`
	Inputs     string `json:"inputs"`
	Rig        int    `json:"rig"`
	Collision  int    `json:"collision"`
	Navigation int    `json:"navigation"`
	Profile    int    `json:"profile"`
	Build      int    `json:"build"`
}

var (
	packName    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	versionName = regexp.MustCompile(`^v\d{1,6}\.\d{1,6}\.\d{1,6}$`) // as scripts/import-openwatch takes it
)

// parseRelease reads the label. An image that does not say all of what it needs is refused: a server with the wrong pack
// does not start, and by then the players are gone.
func parseRelease(label string) (Release, error) {
	var r Release
	if label == "" || label == "<no value>" {
		return r, errors.New("the image does not say which data pack it needs")
	}
	if err := json.Unmarshal([]byte(label), &r); err != nil {
		return r, fmt.Errorf("the image's label %s: %w", Label, err)
	}
	n := r.Pack.Needs
	if r.Schema != 1 || !packName.MatchString(r.Pack.SHA256) || n.Format == 0 || len(n.Decoders) == 0 || n.Inputs == "" || n.Rig == 0 ||
		n.Collision == 0 || n.Navigation == 0 || n.Profile == 0 || n.Build == 0 {
		return r, errors.New("the image does not say fully which data pack it needs: it needs a new data pack first")
	}
	return r, nil
}

// checkPack compares the pack in dir with what the image needs.
func checkPack(dir string, n Needs) error {
	var pack struct {
		Format     int    `json:"format"`
		Build      int    `json:"build"`
		Rig        int    `json:"rigVersion"`
		Collision  int    `json:"collisionVersion"`
		Navigation int    `json:"navigationVersion"`
		Graphs     string `json:"graphs"`
		Models     string `json:"models"`
	}
	var profile struct {
		Version int `json:"version"`
	}
	for name, v := range map[string]any{"pack/pack.json": &pack, "client_profile.json": &profile} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil {
			err = json.Unmarshal(raw, v)
		}
		if err != nil {
			return fmt.Errorf("the data pack: %w", err)
		}
	}
	var build, decoder int
	var inputs string
	// graphs-<build>-d<decoder>-<inputs>.json.gz, as the server itself finds it by name.
	if _, err := fmt.Sscanf(strings.NewReplacer("-d", " ", "-", " ", ".", " ").Replace(strings.TrimPrefix(pack.Graphs, "graphs-")), "%d %d %s", &build, &decoder, &inputs); err != nil {
		return fmt.Errorf("the data pack names its graph data %q", pack.Graphs)
	}
	for _, name := range []string{pack.Graphs, pack.Models} {
		if name == "" || name != filepath.Base(name) {
			return errors.New("the data pack names a file outside it")
		}
		if _, err := os.Stat(filepath.Join(dir, "pack", name)); err != nil {
			return fmt.Errorf("the data pack is not whole: %w", err)
		}
	}
	if !slices.Contains(n.Decoders, decoder) {
		return fmt.Errorf("the data pack does not fit: its graph data is of decoder %d, and the image reads %v", decoder, n.Decoders)
	}
	if inputs != n.Inputs {
		return fmt.Errorf("the data pack does not fit: inputs %s, and the image needs %s", inputs, n.Inputs)
	}
	for _, c := range []struct {
		what      string
		has, need int
	}{{"format", pack.Format, n.Format}, {"game build", pack.Build, n.Build}, {"game build of the graph data", build, n.Build}, {"rig version", pack.Rig, n.Rig},
		{"collision version", pack.Collision, n.Collision}, {"navigation version", pack.Navigation, n.Navigation}, {"client profile version", profile.Version, n.Profile}} {
		if c.has != c.need {
			return fmt.Errorf("the data pack does not fit: %s %d, and the image needs %d", c.what, c.has, c.need)
		}
	}
	return nil
}

// label reads what the image says of itself, once its signature was good. That an image is on this machine says nothing: the one
// with a signature gets here unchecked. The signature names the digest, and docker checks what it fetches against that: so the
// label is as good as the signature.
func (d *Docker) label(ctx context.Context, ref string) (string, error) {
	inspect := func() (string, error) {
		out, err := run(ctx, 30*time.Second, nil, "image", "inspect", "--format", `{{index .Config.Labels "`+Label+`"}}`, ref)
		return strings.TrimSpace(string(out)), err
	}
	label, missing := inspect()
	if missing == nil && d.trusted(ref) {
		return label, d.trust(ref)
	}
	if err := d.verify(ctx, ref); err != nil {
		return "", err
	}
	if err := d.trust(ref); err != nil {
		return "", err
	}
	if missing == nil {
		return label, nil
	}
	if err := d.fetch(ctx, 10*time.Minute, ref); err != nil {
		return "", err
	}
	return inspect()
}

// checkVersion refuses an image older than the one in use: our key signed the old versions too, with the holes they have.
func (d *Docker) checkVersion(ctx context.Context, ref, inUse string) error {
	var versions [2][]int
	for i, image := range []string{ref, inUse} {
		label, err := d.label(ctx, image)
		if err != nil {
			return fmt.Errorf("the version of %s: %w", image, err)
		}
		var r Release
		if json.Unmarshal([]byte(label), &r) != nil || !versionName.MatchString(r.Version) {
			return fmt.Errorf("%s does not say its version, so it could be older than the server's: it is not used", image)
		}
		for part := range strings.SplitSeq(r.Version[1:], ".") {
			n, err := strconv.Atoi(part)
			if err != nil {
				return err
			}
			versions[i] = append(versions[i], n)
		}
	}
	if slices.Compare(versions[0], versions[1]) < 0 {
		return errors.New("it is an older version than the server's, which the agent refuses")
	}
	return nil
}

// ready makes sure that ref can start here: the image is on this machine, its signature was good, and there is a data pack that
// fits it. It gives the pack.
func (d *Docker) ready(ctx context.Context, ref string) (string, error) {
	label, err := d.label(ctx, ref)
	if err != nil {
		return "", err
	}
	r, err := parseRelease(label)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(d.Packs, r.Pack.SHA256)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := d.prunePacks(); err != nil {
			return "", err
		}
		if _, err := command(ctx, time.Hour, nil, d.FetchPack, r.Pack.SHA256); err != nil {
			return "", fmt.Errorf("the data pack of %s: %w", r.Version, err)
		}
	}
	return r.Pack.SHA256, checkPack(dir, r.Pack.Needs)
}

// prunePacks deletes the packs that the configured image does not use, before a new one takes its place on the disk.
func (d *Docker) prunePacks() error {
	_, used, err := d.configured()
	if errors.Is(err, os.ErrNotExist) || used == "" {
		return nil
	}
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(d.Packs)
	for _, e := range entries {
		if packName.MatchString(e.Name()) && e.Name() != used {
			err = errors.Join(err, os.RemoveAll(filepath.Join(d.Packs, e.Name())))
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
