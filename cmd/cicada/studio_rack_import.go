package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"m31labs.dev/cicada/edit/editlog"
	"m31labs.dev/cicada/host/clap"
	"m31labs.dev/cicada/project"
)

func (s *studio) rackImport(w http.ResponseWriter, r *http.Request, m *studioPluginManager, req soundRequest, prior *sessionRack, p *project.Project) {
	bindings, err := s.savedBindings()
	if err != nil {
		studioPluginError(w, 409, "binding_store", err.Error())
		return
	}
	var doc *rackFile
	if req.Preset == "" {
		doc, err = portableRack(prior, bindings)
	} else {
		doc, err = s.readRackFile(req.Preset, req.Library)
	}
	if err != nil {
		studioPluginError(w, 422, "rack_file", err.Error())
		return
	}
	plan, err := planRack(m, req, doc, prior, bindings, p)
	if err != nil {
		studioPluginError(w, 422, "invalid_resolution", err.Error())
		return
	}
	if req.Action == "plan_import" {
		studioJSON(w, 200, plan)
		return
	}
	if !plan.Ready {
		studioPluginError(w, 409, "unresolved_plugins", "resolve every stage with plan_import")
		return
	}
	if req.PlanID != plan.ID {
		studioPluginError(w, 409, "plan_changed", "review the current plan_import result before importing")
		return
	}
	if plan.Replace && !req.Replace {
		studioPluginError(w, 409, "rack_conflict", "use replace:true to replace the closed rack and matching bindings")
		return
	}
	if err := s.installRack(r.Context(), m, req, plan); err != nil {
		studioPluginError(w, 409, "import_failed", err.Error())
		return
	}
	studioJSON(w, 200, map[string]any{"rack": plan.rack.view(m), "missing_macros": plan.MissingMacros, "bindings": len(plan.bindings)})
}

// The temporary workers never attach to the transport. Require the same
// state, override and automation restore as load_rack before replacing a save.
func (s *studio) probeRack(ctx context.Context, rack *sessionRack) error {
	preset := pluginPreset{Schema: pluginPresetSchema, Mode: rack.Mode, Stages: rack.Stages}
	if err := preset.verify("import"); err != nil {
		return errRackChanged
	}
	st := rack.Stages[0]
	head, err := clap.OpenSlot(ctx, clap.SlotConfig{ExpectedSHA256: st.Pin, PluginPath: st.Plugin, PluginID: st.ID, SampleRate: s.pluginRate(), MaxFrames: 512})
	if err != nil {
		return errors.New("cannot open the selected head plugin")
	}
	defer head.Close()
	if err := preset.restore(ctx, head); err != nil {
		return errors.New("could not restore the chain. Check plugin compatibility or try controls_only for a device with incompatible state")
	}
	return nil
}

func (s *studio) installRack(ctx context.Context, m *studioPluginManager, req soundRequest, plan *rackPlan) error {
	root, err := s.rackRoot()
	if err != nil {
		return err
	}
	dir := filepath.Join(root, bindingDigest(req.Track))
	if os.MkdirAll(dir, 0700) != nil {
		return errRackStore
	}
	path := filepath.Join(dir, "rack.json")
	lock, err := editlog.AcquirePublicationLock(path)
	if err != nil {
		return errRackStore
	}
	defer lock.Close()
	prior, err := readRack(dir)
	if err != nil || prior.id() != req.RackID {
		return errRackChanged
	}
	// Unreferenced blobs are collected on either path, including a rejected
	// state load. Files reachable from the previous save survive any refusal.
	keep := prior
	defer func() { cleanRackStates(dir, keep) }()
	next := plan.rack
	for i := range next.Stages {
		st := &next.Stages[i]
		if st.StateSHA == "" {
			continue
		}
		st.statePath = filepath.Join(dir, st.StateSHA+".state")
		if err := publishWorkspaceFile(st.statePath, func(w io.Writer) error { _, err := w.Write(plan.states[st.StateSHA]); return err }); err != nil {
			return errRackStore
		}
	}
	if err := s.probeRack(ctx, next); err != nil {
		return err
	}
	err = s.changeBindings(func(d *bindingStore) error {
		if bindingDigest(*d) != plan.priorBindings {
			return errRackChanged
		}
		d.Entries = slices.DeleteFunc(d.Entries, func(b savedBinding) bool { return prior.owns(b) || next.owns(b) })
		d.Entries = append(d.Entries, plan.bindings...)
		return nil
	}, func() error {
		source, err := os.ReadFile(s.path)
		if err != nil || studioRevision(source) != req.Revision || ctx.Err() != nil {
			return fmt.Errorf("refresh the score and plan again")
		}
		if err := publishWorkspaceFile(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(next) }); err != nil {
			return errRackStore
		}
		return nil
	})
	if err != nil {
		return err
	}
	keep = next
	m.rackIDs[req.Track] = next.id()
	delete(m.rackErrors, req.Track)
	m.edits[req.Track]++
	return nil
}
