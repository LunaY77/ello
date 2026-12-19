package mailbox

import (
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/model"
)

func TestFormatDeliveryText(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }

	cases := []struct {
		name string
		row  *model.BotMessage
		want string
	}{
		{
			name: "includes from_session_id when present",
			row: &model.BotMessage{
				ID:            "bmsg_1",
				SwarmID:       "swm_1",
				FromBotID:     "bot_sender",
				FromSessionID: strPtr("sess_origin_1"),
				Kind:          "task",
				PayloadJSON:   `{"body":"hello"}`,
			},
			want: "[mail:task] from=bot_sender msg_id=bmsg_1 swarm_id=swm_1 from_session_id=sess_origin_1\n{\"body\":\"hello\"}",
		},
		{
			name: "trims surrounding whitespace on from_session_id",
			row: &model.BotMessage{
				ID:            "bmsg_2",
				SwarmID:       "swm_1",
				FromBotID:     "bot_sender",
				FromSessionID: strPtr("  sess_origin_2  "),
				Kind:          "reply",
				PayloadJSON:   `{"body":"done"}`,
			},
			want: "[mail:reply] from=bot_sender msg_id=bmsg_2 swarm_id=swm_1 from_session_id=sess_origin_2\n{\"body\":\"done\"}",
		},
		{
			name: "omits from_session_id when nil",
			row: &model.BotMessage{
				ID:            "bmsg_3",
				SwarmID:       "swm_1",
				FromBotID:     "bot_sender",
				FromSessionID: nil,
				Kind:          "handoff",
				PayloadJSON:   `{"body":"without-origin"}`,
			},
			want: "[mail:handoff] from=bot_sender msg_id=bmsg_3 swarm_id=swm_1\n{\"body\":\"without-origin\"}",
		},
		{
			name: "omits from_session_id when blank",
			row: &model.BotMessage{
				ID:            "bmsg_4",
				SwarmID:       "swm_1",
				FromBotID:     "bot_sender",
				FromSessionID: strPtr("   \t  "),
				Kind:          "question",
				PayloadJSON:   `{"question":"status?"}`,
			},
			want: "[mail:question] from=bot_sender msg_id=bmsg_4 swarm_id=swm_1\n{\"question\":\"status?\"}",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatDeliveryText(tc.row); got != tc.want {
				t.Fatalf("formatDeliveryText() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFormatBatchDeliveryText(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	m1 := &model.BotMessage{
		ID:            "bmsg_1",
		SwarmID:       "swm_1",
		FromBotID:     "bot_1",
		FromSessionID: strPtr("sess_1"),
		Kind:          "reply",
		PayloadJSON:   `{"body":"first"}`,
	}
	m2 := &model.BotMessage{
		ID:            "bmsg_2",
		SwarmID:       "swm_1",
		FromBotID:     "bot_2",
		FromSessionID: strPtr("sess_2"),
		Kind:          "reply",
		PayloadJSON:   `{"body":"second"}`,
	}

	// Single-item batch MUST stay byte-for-byte identical to formatDeliveryText.
	if got, want := formatBatchDeliveryText([]*model.BotMessage{m1}), formatDeliveryText(m1); got != want {
		t.Fatalf("single-item batch = %q, want %q", got, want)
	}

	gotMulti := formatBatchDeliveryText([]*model.BotMessage{m1, m2})
	wantMulti := "[mail:batch count=2]\n" +
		"[mail:reply] from=bot_1 msg_id=bmsg_1 swarm_id=swm_1 from_session_id=sess_1\n{\"body\":\"first\"}\n---\n" +
		"[mail:reply] from=bot_2 msg_id=bmsg_2 swarm_id=swm_1 from_session_id=sess_2\n{\"body\":\"second\"}"
	if gotMulti != wantMulti {
		t.Fatalf("multi-item batch =\n%s\nwant:\n%s", gotMulti, wantMulti)
	}
}
