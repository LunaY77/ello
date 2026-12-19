package app

import (
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
)

// wireSessionPromptAssembler attaches Ello's structured Bot Host System Prompt
// assembler to the session RunScheduler so Native, Claude, Codex, and AGY runs
// all receive a uniform, secret-redacted host prompt rooted at dataDir.
func wireSessionPromptAssembler(sessSvc *sessionsvc.Service, dataDir string, redactor *SecretRedactorAdapter) {
	if sessSvc == nil || sessSvc.Scheduler() == nil {
		return
	}
	secRedactor := redactor.Redactor()
	sessSvc.Scheduler().SetPromptAssembler(sessionprompt.NewAssembler(sessionprompt.Options{
		ElloHome: dataDir,
		Redactor: secRedactor,
	}))
}
