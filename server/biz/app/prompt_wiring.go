package app

import (
	"log/slog"
	"strings"

	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
)

// wireSessionPromptAssembler materializes Ello's embedded official CLI skill
// bundle under dataDir and attaches the structured Bot Host System Prompt
// assembler to the session Service and RunScheduler so live runs and
// prompt-preview endpoints all share one uniform, secret-redacted pipeline.
func wireSessionPromptAssembler(sessSvc *sessionsvc.Service, dataDir string, redactor *SecretRedactorAdapter) {
	if sessSvc == nil || sessSvc.Scheduler() == nil {
		return
	}
	var bundledSkillPath string
	if strings.TrimSpace(dataDir) != "" {
		skillPath, err := sessionprompt.EnsureBundledSkills(dataDir)
		if err != nil {
			slog.Warn("failed to materialize bundled ello skills", "data_dir", dataDir, "err", err)
		} else {
			bundledSkillPath = skillPath
		}
	}
	secRedactor := redactor.Redactor()
	sessSvc.SetPromptAssembler(sessionprompt.NewAssembler(sessionprompt.Options{
		ElloHome:         dataDir,
		BundledSkillPath: bundledSkillPath,
		Redactor:         secRedactor,
	}))
}
