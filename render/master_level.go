package render

import (
	"m31labs.dev/cicada/kernel"
	"m31labs.dev/cicada/kernel/cmd"
	"m31labs.dev/cicada/kernel/engine"
	"m31labs.dev/cicada/notation"
)

// movesMasterLevel reports whether an automate lane or a scene setting moves
// the master level while the song plays. Only the scheduled engine moves
// them: the direct WAV mixer holds each as one static factor. A route or a
// macro that targets the master level reaches the engine the way every macro
// target does: scheduledEngineReason sends a macro there only with --macro or
// --state, so a macro mapped to master.level alone does not select it.
func movesMasterLevel(score *notation.Score) bool {
	for _, lane := range score.Automation {
		if isMasterLevelPath(lane.Path) {
			return true
		}
	}
	for _, scene := range score.Scenes {
		for _, setting := range scene.Settings {
			if isMasterLevelPath(setting.Path) {
				return true
			}
		}
	}
	return false
}

func isMasterLevelPath(path string) bool {
	return path == "master.level"
}

// configMovesMasterLevel reports whether anything in the compiled schedule
// moves the master level while it plays: an automate lane, a scene setting, a
// macro mapping, a route, or a live command. The master cache cannot serve such
// a score. It stores the summed buses ahead of the master level and plays them
// back through a master stage that starts no lanes and takes no commands, so
// a replay would lose the level changes.
func configMovesMasterLevel(cfg *engine.Config, live []cmd.Command) bool {
	for _, c := range cfg.Automation {
		if kernel.ParamID(c.Index) == kernel.ParamMixMasterLevel {
			return true
		}
	}
	for _, c := range live {
		if c.Op == cmd.OpSetParam && kernel.ParamID(c.Index) == kernel.ParamMixMasterLevel {
			return true
		}
	}
	for _, scene := range cfg.Scenes {
		for _, setting := range scene.Settings {
			if setting.ID == kernel.ParamMixMasterLevel {
				return true
			}
		}
	}
	for _, m := range cfg.MacroMappings {
		if kernel.ParamID(m.Param) == kernel.ParamMixMasterLevel {
			return true
		}
	}
	for _, r := range cfg.Routes {
		if kernel.ParamID(r.Param) == kernel.ParamMixMasterLevel {
			return true
		}
	}
	return false
}
