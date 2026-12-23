package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
)

const (
	rackFileSchema = "cicada.portable_rack.v1"
	rackExtension  = ".cicadarack"
	maxRackBytes   = 64 << 20
)

// This wire format has no executable or state paths, track IDs, worker
// handles, local binding identities or permission to resume on startup.
type rackFile struct {
	Schema string      `json:"schema"`
	OS     string      `json:"os"`
	Arch   string      `json:"arch"`
	Mode   string      `json:"mode"`
	Stages []fileStage `json:"stages"`
}

type rackIdentity struct {
	Format  string `json:"format"`
	Module  string `json:"module"`
	ID      string `json:"plugin_id"`
	Name    string `json:"name"`
	Vendor  string `json:"vendor"`
	Version string `json:"version"`
	Pin     string `json:"plugin_sha256"`
}

type fileStage struct {
	rackIdentity
	Bypass     bool                      `json:"bypass,omitempty"`
	Controls   map[uint32]string         `json:"controls,omitempty"`
	Params     []claphost.ParamOverride  `json:"params,omitempty"`
	Automation []claphost.AutomationLane `json:"automation,omitempty"`
	Bindings   []fileBinding             `json:"bindings,omitempty"`
	StateSHA   string                    `json:"state_sha256,omitempty"`
	State      []byte                    `json:"state,omitempty"`
}

type fileBinding struct {
	clap.MacroBinding
	Parameter string `json:"parameter"`
}

func rackControlNames(st presetStage, params []claphost.ParameterInfo) map[uint32]string {
	names := make(map[uint32]string)
	for _, p := range st.Params {
		if id, err := strconv.ParseUint(p.ID, 10, 32); err == nil {
			names[uint32(id)] = ""
		}
	}
	for _, l := range st.Automation {
		names[l.ParamID] = ""
	}
	for _, p := range params {
		if _, ok := names[p.ID]; ok {
			names[p.ID] = p.Name
		}
	}
	return names
}

func (r *sessionRack) target(i int) bindingTarget {
	info := func(st presetStage) clap.SlotInfo {
		return clap.SlotInfo{PluginPath: st.Plugin, PluginID: st.ID, PluginSHA256: st.Pin}
	}
	return bindingTarget{Track: r.Track, Mode: r.Mode, Stage: i, PluginID: r.Stages[i].ID, Device: deviceKey(info(r.Stages[0]), info(r.Stages[i]))}
}

func rackSHA(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// Older local saves predate the vendor, version and control names. Only
// the original pinned binary can supply that history. A newer installation
// must not silently become the source version during export or repair.
func completeRackMetadata(st *presetStage, name string) {
	if st.Vendor != "" || st.Version != "" || st.Controls != nil {
		return
	}
	if pin, err := claphost.FileSHA256(st.Plugin); err != nil || pin != st.Pin {
		return
	}
	info, err := claphost.Inspect("", st.Plugin, st.ID)
	if err != nil || info.PluginSHA256 != st.Pin {
		return
	}
	for _, desc := range info.Plugins {
		if desc.ID == st.ID && desc.Name == name {
			st.Vendor, st.Version = desc.Vendor, desc.Version
			st.Controls = rackControlNames(*st, desc.Parameters)
			return
		}
	}
}

func portableRack(r *sessionRack, bindings bindingStore) (*rackFile, error) {
	if r == nil {
		return nil, errors.New("save a rack first")
	}
	doc := &rackFile{Schema: rackFileSchema, OS: runtime.GOOS, Arch: runtime.GOARCH, Mode: r.Mode}
	remaining := int64(maxRackBytes)
	for i, st := range r.Stages {
		completeRackMetadata(&st, r.Names[i])
		module, format := claphost.ModuleIdentity(st.Plugin)
		fx := fileStage{
			rackIdentity: rackIdentity{Format: format, Module: module, ID: st.ID, Name: r.Names[i], Vendor: st.Vendor, Version: st.Version, Pin: st.Pin},
			Bypass:       st.Bypass, Params: st.Params, Controls: st.Controls, Automation: st.Automation, StateSHA: st.StateSHA,
		}
		if st.StateSHA != "" {
			data, err := readRackBytes(st.statePath, remaining)
			if err != nil || rackSHA(data) != st.StateSHA {
				return nil, fmt.Errorf("stage %d has missing, changed or oversized state", i)
			}
			remaining -= int64(len(data))
			fx.State = data
		}
		target := r.target(i)
		for _, b := range bindings.Entries {
			if b.bindingTarget == target {
				fx.Bindings = append(fx.Bindings, fileBinding{b.MacroBinding, b.Parameter})
			}
		}
		doc.Stages = append(doc.Stages, fx)
	}
	return doc, doc.validate()
}

func (d *rackFile) validate() error {
	if d.Schema != rackFileSchema || d.OS == "" || d.Arch == "" || d.Mode != "effect" && d.Mode != "instrument" || len(d.Stages) < 1 || len(d.Stages) > claphost.MaxInserts+1 {
		return errors.New("invalid or unsupported rack file")
	}
	for i, fx := range d.Stages {
		_, err := hex.DecodeString(fx.Pin)
		if err != nil || len(fx.Pin) != 64 || fx.ID == "" || fx.Name == "" || strings.TrimSpace(fx.Module) == "" || strings.ContainsAny(fx.Module, "/\\:") || !slices.Contains([]string{"clap", "vst3", "au"}, fx.Format) {
			return fmt.Errorf("invalid plugin identity at stage %d", i)
		}
		if (fx.StateSHA == "") != (len(fx.State) == 0) || len(fx.State) > 0 && rackSHA(fx.State) != fx.StateSHA {
			return fmt.Errorf("invalid state checksum at stage %d", i)
		}
		if _, err := claphost.EncodeAutomation(fx.Automation); err != nil {
			return fmt.Errorf("invalid automation at stage %d", i)
		}
	}
	return nil
}

func readRackBytes(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return boundedRackBytes(f, limit)
}

func boundedRackBytes(f *os.File, limit int64) ([]byte, error) {
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errRackFile
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errRackFile
	}
	return data, nil
}

var errRackFile = errors.New("cannot access the rack file, check its name, folder and 64 MiB size limit")

func validRackName(name string) bool {
	return presetNamePattern.MatchString(name) && strings.TrimSpace(name) == name && !strings.HasSuffix(name, ".") && filepath.IsLocal(name)
}

// A project can supply data, never a destination outside its own directory.
func (s *studio) rackFolder(library, create bool) (*os.Root, error) {
	parent := filepath.Dir(s.path)
	if library {
		dir, err := studioProfileDir()
		if err != nil {
			return nil, errRackFile
		}
		parent = dir
		if create && os.MkdirAll(dir, 0700) != nil {
			return nil, errRackFile
		}
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if create {
		if err := root.Mkdir("racks", 0700); err != nil && !os.IsExist(err) {
			return nil, errRackFile
		}
	}
	info, err := root.Lstat("racks")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errRackFile
	}
	return root.OpenRoot("racks")
}

func (s *studio) rackFiles(library bool) ([]string, error) {
	names := []string{}
	dir, err := s.rackFolder(library, false)
	if errors.Is(err, os.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, errRackFile
	}
	defer dir.Close()
	files, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, errRackFile
	}
	for _, file := range files {
		if name, ok := strings.CutSuffix(file.Name(), rackExtension); ok && file.Type().IsRegular() && validRackName(name) {
			names = append(names, name)
		}
	}
	return names, nil
}

func (s *studio) writeRackFile(name string, library bool, d *rackFile) (string, error) {
	if !validRackName(name) {
		return "", errRackFile
	}
	data, err := json.Marshal(d)
	if err != nil || len(data) > maxRackBytes {
		return "", errRackFile
	}
	dir, err := s.rackFolder(library, true)
	if err != nil {
		return "", errRackFile
	}
	defer dir.Close()
	path := name + rackExtension
	f, err := dir.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return "", errors.New("choose an unused rack file name")
	}
	if err != nil {
		return "", errRackFile
	}
	_, err = f.Write(data)
	if errors.Join(err, f.Sync(), f.Close()) != nil {
		_ = dir.Remove(path)
		return "", errRackFile
	}
	return rackSHA(data), nil
}

func (s *studio) readRackFile(name string, library bool) (*rackFile, error) {
	if !validRackName(name) {
		return nil, errRackFile
	}
	dir, err := s.rackFolder(library, false)
	if err != nil {
		return nil, errRackFile
	}
	defer dir.Close()
	path := name + rackExtension
	if info, err := dir.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return nil, errRackFile
	}
	f, err := dir.Open(path)
	if err != nil {
		return nil, errRackFile
	}
	defer f.Close()
	data, err := boundedRackBytes(f, maxRackBytes)
	if err != nil {
		return nil, err
	}
	var d rackFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid rack file")
	}
	return &d, d.validate()
}
