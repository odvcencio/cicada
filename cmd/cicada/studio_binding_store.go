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

	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/host/claphost"
)

// Binding state is private to this score on this machine. It contains no
// executable paths, worker handles, transient insert IDs or plugin state.
const bindingStoreSchema = "cicada.studio_bindings.v1"

type bindingTarget struct {
	Track    string `json:"track"`
	Mode     string `json:"mode"`
	Stage    int    `json:"stage"`
	PluginID string `json:"plugin_id"`
	Device   string `json:"device"`
}

type savedBinding struct {
	bindingTarget
	clap.MacroBinding
	Parameter string `json:"parameter"`
}

type bindingStore struct {
	Schema  string         `json:"schema"`
	Entries []savedBinding `json:"bindings"`
}

func bindingDigest(v any) string {
	data, _ := json.Marshal(v)
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func (b savedBinding) id() string { return bindingDigest(b) }

// The same plugin may appear more than once. Match its rack head, binary
// and class as well as its chain position. Never route by display name.
func deviceKey(head, slot clap.SlotInfo) string {
	return bindingDigest([]string{head.PluginPath, head.PluginID, head.PluginSHA256, slot.PluginPath, slot.PluginID, slot.PluginSHA256})
}

func (s *studio) workspaceDir() (string, error) {
	path, err := filepath.Abs(s.path)
	if err != nil {
		return "", err
	}
	return studioWorkstationStateDir(path)
}

func (s *studio) bindingFile() (string, error) {
	dir, err := s.workspaceDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "plugin-bindings.json"), nil
}

var errBindingStorage = errors.New("cannot access saved plugin bindings in this Studio workspace")
var errBindingFormat = errors.New("saved plugin bindings are damaged or from an unsupported version. The file was left untouched")

func (d bindingStore) validate() error {
	if d.Schema != bindingStoreSchema || d.Entries == nil {
		return errBindingFormat
	}
	type key struct {
		bindingTarget
		param uint32
	}
	seen := map[key]bool{}
	for _, b := range d.Entries {
		k := key{b.bindingTarget, b.ParamID}
		if seen[k] || b.Track == "" || b.PluginID == "" || len(b.Device) != 64 || b.Stage < 0 || b.Stage > claphost.MaxInserts || (b.Mode != "effect" && b.Mode != "instrument") || b.Macro == "" || b.From == b.To || b.Curve != "linear" && (b.Curve != "exp" || b.From <= 0 || b.To <= 0) {
			return errBindingFormat
		}
		seen[k] = true
	}
	return nil
}

func readBindings(path string) (bindingStore, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return bindingStore{Schema: bindingStoreSchema, Entries: []savedBinding{}}, nil
	}
	if err != nil {
		return bindingStore{}, errBindingStorage
	}
	defer f.Close()
	var doc bindingStore
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if dec.Decode(&doc) != nil || dec.Decode(new(any)) != io.EOF {
		return bindingStore{}, errBindingFormat
	}
	return doc, doc.validate()
}

func (s *studio) savedBindings() (bindingStore, error) {
	path, err := s.bindingFile()
	if err != nil {
		return bindingStore{}, errBindingStorage
	}
	return readBindings(path)
}

func writeBindings(path string, doc bindingStore) error {
	if err := publishWorkspaceFile(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(doc) }); err != nil {
		return errBindingStorage
	}
	return nil
}

func publishWorkspaceFile(path string, write func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".saving-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = write(tmp); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// editMu serializes this rack. The workspace lock also covers other Studio
// processes. Publish before changing live ownership, so a read-only profile
// never leaves an unsaved live edit. Restore the file on a worker refusal.
func (s *studio) changeBindings(edit func(*bindingStore) error, updateInsert func() error) error {
	path, err := s.bindingFile()
	if err != nil || os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return errBindingStorage
	}
	lock, err := editlog.AcquirePublicationLock(path)
	if err != nil {
		return errBindingStorage
	}
	defer lock.Close()
	before, err := readBindings(path)
	if err != nil {
		return err
	}
	next := bindingStore{Schema: before.Schema, Entries: slices.Clone(before.Entries)}
	if err = edit(&next); err != nil {
		return err
	}
	changed := !slices.Equal(next.Entries, before.Entries)
	if changed {
		if err = next.validate(); err != nil {
			return fmt.Errorf("that control already has a saved binding")
		}
		if err = writeBindings(path, next); err != nil {
			return err
		}
	}
	if updateInsert != nil {
		if err = updateInsert(); err != nil && changed {
			if undo := writeBindings(path, before); undo != nil {
				return fmt.Errorf("%v. Could not restore saved bindings, refresh the rack", err)
			}
		}
	}
	return err
}

func (s *studio) bindAndSave(st soundStage, routes []clap.MacroBinding) error {
	return s.changeBindings(func(d *bindingStore) error {
		for _, b := range routes {
			idx := slices.IndexFunc(st.Parameters, func(p claphost.ParameterInfo) bool { return p.ID == b.ParamID })
			if idx < 0 {
				return fmt.Errorf("choose a continuous plugin parameter without automation")
			}
			param := st.Parameters[idx]
			if err := b.Validate(param); err != nil {
				return err
			}
			d.Entries = append(d.Entries, savedBinding{bindingTarget: st.target(), MacroBinding: b, Parameter: param.Name})
		}
		return nil
	}, func() error { return st.slot.BindMacros(routes, st.Parameters) })
}

func sameRoute(a, b clap.MacroBinding) bool {
	return a.Macro == b.Macro && a.ParamID == b.ParamID && a.From == b.From && a.To == b.To && a.Curve == b.Curve
}

func (s *studio) releaseAndForget(st soundStage, b clap.MacroBinding, lane *claphost.AutomationLane) error {
	return s.changeBindings(func(d *bindingStore) error {
		d.Entries = slices.DeleteFunc(d.Entries, func(saved savedBinding) bool {
			return saved.bindingTarget == st.target() && sameRoute(saved.MacroBinding, b)
		})
		return nil
	}, func() error { return st.slot.ReleaseMacro(b, lane) })
}
