package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
)

// Each score track has one private rack. Publish its manifest last, so a
// rejected state capture never destroys the previous complete chain.
const sessionRackSchema = "cicada.studio_rack.v1"

type sessionRack struct {
	Schema string        `json:"schema"`
	Track  string        `json:"track"`
	Resume bool          `json:"resume"`
	Names  []string      `json:"names"`
	Mode   string        `json:"mode"`
	Stages []presetStage `json:"stages"`
}

type rackSummary struct {
	ID         string       `json:"rack_id"`
	Track      string       `json:"track"`
	Mode       string       `json:"mode"`
	Resume     bool         `json:"resume"`
	Generation uint64       `json:"slot_generation,omitempty"`
	Error      string       `json:"error,omitempty"`
	Stages     []rackDevice `json:"stages"`
}

type rackDevice struct {
	Name       string `json:"name"`
	ID         string `json:"plugin_id"`
	Bypass     bool   `json:"bypass"`
	State      bool   `json:"has_state"`
	Automation int    `json:"automation_lanes"`
}

var errRackStore = errors.New("cannot read or save this track's local rack")
var errRackChanged = errors.New("saved rack changed, refresh rack before continuing")

func (s *studio) rackRoot() (string, error) {
	dir, err := s.workspaceDir()
	if err != nil {
		return "", errRackStore
	}
	return filepath.Join(dir, "plugin-racks"), nil
}

func readRack(dir string) (*sessionRack, error) {
	data, err := os.ReadFile(filepath.Join(dir, "rack.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var rack sessionRack
	if err != nil || json.Unmarshal(data, &rack) != nil || rack.Schema != sessionRackSchema || rack.Track == "" || bindingDigest(rack.Track) != filepath.Base(dir) || (rack.Mode != "instrument" && rack.Mode != "effect") || len(rack.Stages) < 1 || len(rack.Stages) > claphost.MaxInserts+1 || len(rack.Stages) != len(rack.Names) {
		return nil, errRackStore
	}
	for i := range rack.Stages {
		st := &rack.Stages[i]
		if st.StateSHA != "" {
			if _, err := hex.DecodeString(st.StateSHA); err != nil || len(st.StateSHA) != 64 {
				return nil, errRackStore
			}
			st.statePath = filepath.Join(dir, st.StateSHA+".state")
		}
	}
	return &rack, nil
}

func (r *sessionRack) id() string {
	if r == nil {
		return ""
	}
	return bindingDigest(r)
}

func (r *sessionRack) view(m *studioPluginManager) rackSummary {
	_, _, gen := m.bridge.SlotWithGeneration(r.Track)
	v := rackSummary{ID: r.id(), Track: r.Track, Mode: r.Mode, Resume: r.Resume, Generation: gen, Error: m.rackErrors[r.Track]}
	for i, st := range r.Stages {
		v.Stages = append(v.Stages, rackDevice{r.Names[i], st.ID, st.Bypass, st.StateSHA != "", len(st.Automation)})
	}
	return v
}

func (s *studio) sessionRacks(track string) ([]*sessionRack, error) {
	root, err := s.rackRoot()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, errRackStore
	}
	racks := []*sessionRack{}
	var warning error
	for _, entry := range entries {
		if !entry.IsDir() || track != "" && entry.Name() != bindingDigest(track) {
			continue
		}
		r, err := readRack(filepath.Join(root, entry.Name()))
		if err != nil {
			warning = err
			continue
		}
		if r != nil {
			racks = append(racks, r)
		}
	}
	slices.SortFunc(racks, func(a, b *sessionRack) int { return strings.Compare(a.Track, b.Track) })
	return racks, warning
}

func (s *studio) trackRack(track string) (*sessionRack, error) {
	root, err := s.rackRoot()
	if err != nil {
		return nil, err
	}
	return readRack(filepath.Join(root, bindingDigest(track)))
}

func captureRack(m *studioPluginManager, track, dir string, resume bool) (*sessionRack, error) {
	head, mode, ok := m.bridge.Slot(track)
	if !ok {
		return nil, fmt.Errorf("no running rack on %s", track)
	}
	status := m.bridge.Status()[track]
	m.mu.Lock()
	meta := m.meta[track]
	m.mu.Unlock()
	stages := append([]clap.Insert{{Name: status.PluginName, Vendor: meta.Vendor, Version: meta.Version, Parameters: meta.Parameters, Slot: head, Bypass: status.Bypass}}, head.Inserts()...)
	rack := &sessionRack{Schema: sessionRackSchema, Track: track, Mode: mode.String(), Resume: resume}
	for i, fx := range stages {
		if fx.Slot.State() != clap.StateReady {
			return nil, fmt.Errorf("restart plugin %d before saving the rack", i+1)
		}
		info := fx.Slot.Info()
		st := presetStage{Plugin: info.PluginPath, ID: info.PluginID, Pin: info.PluginSHA256, Bypass: fx.Bypass, Params: fx.Slot.SessionOverrides(), Automation: fx.Slot.Automation()}
		st.Vendor, st.Version = fx.Vendor, fx.Version
		st.Controls = rackControlNames(st, fx.Parameters)
		if info.HasState {
			data, err := fx.Slot.SaveState()
			if err != nil || len(data) == 0 {
				return nil, fmt.Errorf("plugin %d did not supply its state", i+1)
			}
			st.StateSHA = fmt.Sprintf("%x", sha256.Sum256(data))
			st.statePath = filepath.Join(dir, st.StateSHA+".state")
			if pin, err := claphost.FileSHA256(st.statePath); err != nil || pin != st.StateSHA {
				if err := publishWorkspaceFile(st.statePath, func(w io.Writer) error { _, e := w.Write(data); return e }); err != nil {
					return nil, errRackStore
				}
			}
		}
		rack.Stages = append(rack.Stages, st)
		rack.Names = append(rack.Names, fx.Name)
	}
	return rack, nil
}

// editMu protects the live slot. The publication lock and last observed
// digest keep an older Studio instance from overwriting another session.
func (s *studio) storeRack(m *studioPluginManager, track string, resume *bool, forgetID string) (*sessionRack, error) {
	root, err := s.rackRoot()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, bindingDigest(track))
	if os.MkdirAll(dir, 0700) != nil {
		return nil, errRackStore
	}
	path := filepath.Join(dir, "rack.json")
	lock, err := editlog.AcquirePublicationLock(path)
	if err != nil {
		return nil, errRackStore
	}
	defer lock.Close()
	prior, err := readRack(dir)
	if err != nil {
		return nil, err
	}
	if forgetID != "" {
		if prior.id() != forgetID {
			return nil, errRackChanged
		}
		if os.Remove(path) != nil {
			return nil, errRackStore
		}
		delete(m.rackIDs, track)
		delete(m.rackErrors, track)
		cleanRackStates(dir, nil)
		return nil, nil
	}
	if id, ok := m.rackIDs[track]; ok && prior.id() != id {
		return nil, errRackChanged
	}
	auto := prior != nil && prior.Resume
	if resume != nil {
		auto = *resume
	}
	next, err := captureRack(m, track, dir, auto)
	if err != nil {
		cleanRackStates(dir, prior)
		return nil, err
	}
	// Permission to start native code belongs to the chosen devices. A
	// replacement or an additional module needs its own opt-in.
	if auto && resume == nil {
		for _, st := range next.Stages {
			if !slices.ContainsFunc(prior.Stages, func(old presetStage) bool {
				return old.Plugin == st.Plugin && old.ID == st.ID && old.Pin == st.Pin
			}) {
				next.Resume = false
				break
			}
		}
	}
	if next.id() != prior.id() {
		if err := publishWorkspaceFile(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(next) }); err != nil {
			cleanRackStates(dir, prior)
			return nil, errRackStore
		}
	}
	cleanRackStates(dir, next)
	m.rackIDs[track] = next.id()
	delete(m.rackErrors, track)
	return next, nil
}

func cleanRackStates(dir string, rack *sessionRack) {
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		name := file.Name()
		if !file.Type().IsRegular() || len(name) != 70 || !strings.HasSuffix(name, ".state") {
			continue
		}
		if _, err := hex.DecodeString(name[:64]); err != nil {
			continue
		}
		if rack == nil || !slices.ContainsFunc(rack.Stages, func(st presetStage) bool { return st.StateSHA == name[:64] }) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func (s *studio) checkpointRack(m *studioPluginManager, track string, result map[string]any) {
	rack, err := s.storeRack(m, track, nil, "")
	if err != nil {
		m.rackErrors[track] = err.Error()
		result["rack_error"] = err.Error()
		return
	}
	result["rack_id"] = rack.id()
}
