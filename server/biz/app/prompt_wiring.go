package app

import (
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
)

// wireSessionPromptAssembler attaches Ello's structured Bot Host System Prompt
// assembler to the session Service and RunScheduler so live runs and
// prompt-preview endpoints all share one uniform, secret-redacted pipeline.
func wireSessionPromptAssembler(sessSvc *sessionsvc.Service, dataDir string, redactor *SecretRedactorAdapter) {
	if sessSvc == nil || sessSvc.Scheduler() == nil {
		return
	}
	secRedactor := redactor.Redactor()
	sessSvc.SetPromptAssembler(sessionprompt.NewAssembler(sessionprompt.Options{
		ElloHome: dataDir,
		Redactor: secRedactor,
	}))
}
