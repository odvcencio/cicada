package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"m31labs.dev/cicada/host/takejournal"
	"m31labs.dev/cicada/internal/wingbeat"
)

func (s *studio) wingbeatDir() (string, error) {
	dir, err := s.workspaceDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wingbeat"), nil
}

type recoveryStatus struct {
	Schema     string              `json:"schema"`
	Recoveries []wingbeat.Recovery `json:"recoveries"`
	Movie      visualJob           `json:"movie"`
	Artifact   *visualArtifact     `json:"artifact,omitempty"`
}

// Recovery needs only the original workspace, never the live device, plugin
// binaries or a successful compilation of the current score.
func (s *studio) wingbeatRecovery(w http.ResponseWriter, req soundRequest) {
	dir, err := s.wingbeatDir()
	if err != nil {
		studioPluginError(w, 500, "recovery", err.Error())
		return
	}
	v := &s.wingbeat
	out := recoveryStatus{Schema: wingbeat.RecoverySchema}
	switch req.Mode {
	case "recovery_status":
		// Poll a running job without rescanning other recordings.
	case "recoveries":
		out.Recoveries, err = wingbeat.Recoveries(dir)
	case "forget_recording":
		err = wingbeat.Forget(dir, req.TakeID)
		if err == nil {
			out.Recoveries, err = wingbeat.Recoveries(dir)
		}
	default:
		take, info, e := wingbeat.Recover(dir, req.TakeID)
		if e != nil {
			studioPluginError(w, 409, "recovery", e.Error())
			return
		}
		if req.PartSeconds != 0 && !info.Multitrack {
			take.Release(true)
			studioPluginError(w, 422, "part_seconds", "choose multitrack to split WAV files")
			return
		}
		v.mu.Lock()
		if v.closed || v.cancel != nil {
			v.mu.Unlock()
			take.Release(true)
			studioPluginError(w, 409, "busy", "Studio is closing or a Wingbeat job is running")
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		v.cancel, v.done, v.discard = cancel, make(chan struct{}), false
		v.job = visualJob{ID: rand.Text(), RecordingID: info.ID, PartSeconds: req.PartSeconds, State: "rendering", Live: true, SourceRevision: info.Revision, Look: wingbeat.Look{Mix: info.Mix}, Multitrack: info.Multitrack, AudioOnly: req.Mode == "recover_audio", SavedSamples: info.Samples, SampleRate: info.Rate}
		out.Movie, out.Artifact = v.job, v.artifact
		go v.export(ctx, v.done, s.path, v.job, take, take.Movie)
		v.mu.Unlock()
		studioJSON(w, 200, out)
		return
	}
	if err != nil {
		studioPluginError(w, 409, "recovery", err.Error())
		return
	}
	v.mu.Lock()
	out.Movie, out.Artifact = v.job, v.artifact
	v.mu.Unlock()
	studioJSON(w, 200, out)
}

// A session becomes visible in one rename. Keep all files under a fresh
// staging name through verification, the final flush and the cancellation check.
func (v *wingbeatStudio) publish(ctx context.Context, path string, job visualJob, take *wingbeat.Take, write movieWriter) (*visualArtifact, []visualArtifact, error) {
	if err := ctx.Err(); err != nil && job.Live {
		return nil, nil, err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	if err = root.MkdirAll("exports", 0755); err != nil {
		return nil, nil, err
	}
	update := func(p wingbeat.Progress) {
		v.mu.Lock()
		v.job.Progress = p
		v.mu.Unlock()
	}
	name := "exports/wingbeat-" + job.ID
	grouped := job.AudioOnly || job.Multitrack
	if !grouped {
		name += ".mov"
	}
	tmp := name + ".part"
	dir, movieName, moviePath := root, tmp, name
	var tracks []visualArtifact
	if grouped {
		if err = root.Mkdir(tmp, 0700); err != nil {
			return nil, nil, err
		}
		defer root.RemoveAll(tmp)
		dir, err = root.OpenRoot(tmp)
		if err != nil {
			return nil, nil, err
		}
		defer func() {
			if dir != nil {
				_ = dir.Close()
			}
		}()
		movieName, moviePath = "performance.mov", name+"/performance.mov"
		var progress func(wingbeat.Progress)
		if job.AudioOnly {
			progress = update
		}
		files, err := take.WriteTrackParts(ctx, dir, job.PartSeconds, progress)
		if err != nil {
			return nil, nil, err
		}
		if job.Multitrack {
			if err := saveLaneMetadata(dir, take, files); err != nil {
				return nil, nil, err
			}
		}
		for _, file := range files {
			info, err := dir.Stat(file)
			if err != nil {
				return nil, nil, err
			}
			tracks = append(tracks, visualArtifact{job.ID, name + "/" + file, job.SourceRevision, info})
		}
	}
	var artifact *visualArtifact
	if !job.AudioOnly {
		f, err := dir.OpenFile(movieName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, nil, err
		}
		if !grouped {
			defer root.Remove(tmp)
		}
		err = write(ctx, f, update)
		if err == nil {
			err = f.Sync()
		}
		info, statErr := f.Stat()
		if err = errors.Join(err, statErr, f.Close()); err != nil {
			return nil, nil, err
		}
		artifact = &visualArtifact{job.ID, moviePath, job.SourceRevision, info}
	}
	if grouped {
		if err = syncWingbeatDir(dir, "."); err != nil {
			return nil, nil, err
		}
		err = dir.Close()
		dir = nil
		if err != nil {
			return nil, nil, err
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err = root.Rename(tmp, name); err != nil {
		return nil, nil, err
	}
	if err = syncWingbeatDir(root, "exports"); err != nil {
		return nil, nil, err
	}
	if err = syncWingbeatDir(root, "."); err != nil {
		return nil, nil, err
	}
	return artifact, tracks, nil
}

func syncWingbeatDir(dir *os.Root, name string) error {
	f, err := dir.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	return takejournal.SyncRecordingDirectory(f)
}
