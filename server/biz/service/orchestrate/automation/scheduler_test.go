package automation

import (
	"context"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func TestComputeNextSleepDurationSkipsInactiveBotsAndAvoidsBusySpin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := dal.Open(ctx, dal.Options{Path: ":memory:"})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	eng, err := NewAutomationEngine(db, WithAutomationWorkspaceRoot(t.TempDir()))
	if err != nil {
		t.Fatalf("NewAutomationEngine: %v", err)
	}
	t.Cleanup(eng.Close)

	now := db.Now()
	nowISO := dal.FormatISO(now)
	overdueISO := dal.FormatISO(now.Add(-5 * time.Minute))

	seedBot := func(name string, enabled, paused int64, archivedAt *string) string {
		t.Helper()
		id := constants.MustNewPrefixedID(constants.PrefixBot)
		if cErr := db.WriterQuery.Bot.WithContext(ctx).Create(&model.Bot{
			ID:               id,
			Name:             name,
			NameKey:          name,
			DefaultHarnessID: "native",
			Enabled:          enabled,
			Paused:           paused,
			ArchivedAt:       archivedAt,
			Revision:         1,
			CreatedAt:        nowISO,
			UpdatedAt:        nowISO,
		}); cErr != nil {
			t.Fatalf("seed bot %s: %v", name, cErr)
		}
		return id
	}

	pausedBot := seedBot("sched-paused-bot", 1, 1, nil)
	disabledBot := seedBot("sched-disabled-bot", 0, 0, nil)
	archivedBot := seedBot("sched-archived-bot", 1, 0, &nowISO)
	activeBot := seedBot("sched-active-bot", 1, 0, nil)

	seedAuto := func(botID, name string, trigger TriggerKind, once int64, nextFire, deadline *string) string {
		t.Helper()
		id := constants.MustNewPrefixedID(constants.PrefixAutomation)
		if cErr := db.WriterQuery.Automation.WithContext(ctx).Create(&model.Automation{
			ID:               id,
			Name:             name,
			BotID:            botID,
			TriggerKind:      string(trigger),
			Timezone:         "UTC",
			OverlapPolicy:    string(OverlapSkip),
			PrecheckTimeoutS: 30,
			Prompt:           "check",
			DeliveryPolicy:   string(DeliveryNever),
			Enabled:          1,
			NextFireAt:       nextFire,
			LastStatus:       string(LastIdle),
			Revision:         1,
			CreatedAt:        nowISO,
			UpdatedAt:        nowISO,
			Once:             once,
			DeadlineAt:       deadline,
		}); cErr != nil {
			t.Fatalf("seed automation %s: %v", name, cErr)
		}
		return id
	}

	// Overdue cron + overdue once-deadline rows owned by paused/disabled/archived bots.
	seedAuto(pausedBot, "Paused Overdue Once", TriggerEvent, 1, nil, &overdueISO)
	seedAuto(pausedBot, "Paused Overdue Cron", TriggerCron, 0, &overdueISO, nil)
	seedAuto(disabledBot, "Disabled Overdue Once", TriggerEvent, 1, nil, &overdueISO)
	seedAuto(archivedBot, "Archived Overdue Cron", TriggerCron, 0, &overdueISO, nil)

	// 1. With no active-bot triggers due, sleep must stay at pollInterval (no 10ms busy-spin).
	if got := eng.computeNextSleepDuration(ctx); got != eng.pollInterval {
		t.Fatalf("computeNextSleepDuration with only inactive overdue bots = %v, want %v", got, eng.pollInterval)
	}

	// 2. An active bot's future next_fire_at must not be masked by inactive bots' overdue rows.
	activeCronISO := dal.FormatISO(db.Now().Add(450 * time.Millisecond))
	seedAuto(activeBot, "Active Future Cron", TriggerCron, 0, &activeCronISO, nil)
	gotCron := eng.computeNextSleepDuration(ctx)
	if gotCron <= 100*time.Millisecond || gotCron >= eng.pollInterval {
		t.Fatalf("computeNextSleepDuration with active future cron = %v, want in (100ms, %v)", gotCron, eng.pollInterval)
	}

	// 3. An active bot's earlier once deadline_at must likewise win cleanly without being masked.
	activeOnceISO := dal.FormatISO(db.Now().Add(250 * time.Millisecond))
	seedAuto(activeBot, "Active Future Once", TriggerEvent, 1, nil, &activeOnceISO)
	gotOnce := eng.computeNextSleepDuration(ctx)
	if gotOnce <= 50*time.Millisecond || gotOnce >= gotCron {
		t.Fatalf("computeNextSleepDuration with active future once deadline = %v, want in (50ms, %v)", gotOnce, gotCron)
	}
}
