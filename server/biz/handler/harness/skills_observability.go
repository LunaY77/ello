package harness

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"google.golang.org/protobuf/types/known/structpb"

	harnessmodel "github.com/LunaY77/ello/server/biz/model/public/harness"
	"github.com/LunaY77/ello/server/biz/pack"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// ListSkills handles GET /v1/skills.
func (h *Handler) ListSkills(ctx context.Context, c *app.RequestContext) {
	var req harnessmodel.ListSkillsRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	svc := h.skills
	if svc == nil {
		svc = harnesssvc.NewSkillService(harnesssvc.SkillServiceOptions{})
	}
	resp, err := svc.ListSkills(ctx, harnesssvc.SkillListQuery{
		HarnessID:   req.GetHarnessId(),
		Source:      req.GetSource(),
		ProjectRoot: req.GetProjectRoot(),
		BotRoot:     req.GetBotRoot(),
		Query:       req.GetQ(),
	})
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

// GetObservabilityStatus handles GET /v1/observability/status.
func (h *Handler) GetObservabilityStatus(ctx context.Context, c *app.RequestContext) {
	var req harnessmodel.GetObservabilityStatusRequest
	if err := pack.Bind(c, &req); err != nil {
		pack.Error(c, err)
		return
	}
	svc := h.observability
	if svc == nil {
		svc = harnesssvc.NewObservabilityService(harnesssvc.ObservabilityOptions{})
	}
	pack.OK(c, svc.GetStatus(ctx))
}

// CreateRunScore handles POST /v1/runs/:run_id/score.
func (h *Handler) CreateRunScore(ctx context.Context, c *app.RequestContext) {
	var req harnessmodel.CreateRunScoreRequest
	fields, err := pack.BindPatch(c, &req)
	if err != nil {
		pack.Error(c, err)
		return
	}
	if !fields.Has("value") || fields.IsNull("value") {
		pack.Error(c, errno.ValidationError.WithMessage("value is required."))
		return
	}
	scoreVal, err := extractScoreValue(req.GetValue())
	if err != nil {
		pack.Error(c, err)
		return
	}
	metaRaw, err := extractScoreMetadata(req.GetMetadata(), fields)
	if err != nil {
		pack.Error(c, err)
		return
	}

	in := harnesssvc.RunScoreInput{
		RunID:         req.GetRunId(),
		Value:         scoreVal,
		TraceID:       req.TraceId,
		ObservationID: req.ObservationId,
		Comment:       req.Comment,
		MetadataJSON:  metaRaw,
	}
	if req.Name != nil {
		in.Name = *req.Name
	}
	if req.Source != nil {
		in.Source = *req.Source
	}
	if req.DataType != nil {
		dt := tracer.ScoreDataType(strings.TrimSpace(*req.DataType))
		in.DataType = &dt
	}

	svc := h.observability
	if svc == nil {
		svc = harnesssvc.NewObservabilityService(harnesssvc.ObservabilityOptions{})
	}
	resp, err := svc.CreateRunScore(ctx, in)
	if err != nil {
		pack.Error(c, err)
		return
	}
	pack.OK(c, resp)
}

func extractScoreValue(v *structpb.Value) (harnesssvc.ScoreValue, error) {
	if v == nil {
		return harnesssvc.ScoreValue{}, errno.ValidationError.WithMessage("value is required.")
	}
	switch kind := v.GetKind().(type) {
	case *structpb.Value_NumberValue:
		return harnesssvc.ScoreValue{Kind: harnesssvc.ScoreValueNumber, Number: kind.NumberValue}, nil
	case *structpb.Value_BoolValue:
		return harnesssvc.ScoreValue{Kind: harnesssvc.ScoreValueBool, Bool: kind.BoolValue}, nil
	case *structpb.Value_StringValue:
		return harnesssvc.ScoreValue{Kind: harnesssvc.ScoreValueString, String: kind.StringValue}, nil
	default:
		return harnesssvc.ScoreValue{}, errno.ValidationError.WithMessage("value must be a number, boolean, or string.")
	}
}

func extractScoreMetadata(st *structpb.Struct, fields pack.FieldSet) (json.RawMessage, error) {
	if !fields.Has("metadata") || fields.IsNull("metadata") || st == nil {
		return nil, nil
	}
	raw, err := st.MarshalJSON()
	if err != nil {
		return nil, errno.ValidationError.WithMessage("metadata must be a JSON object.")
	}
	return json.RawMessage(raw), nil
}
