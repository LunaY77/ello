package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// MemoryService coordinates Bot SOUL.md, Bot/Project Markdown topic memory,
// and snapshot-backed Memory Tidy + Undo strictly inside an os.OpenRoot sandbox.
type MemoryService struct {
	db           *dal.DBPair
	sandbox      *rootSandbox
	maxSnapshots int
	logger       *slog.Logger

	locksMu  sync.Mutex
	botLocks map[string]*sync.Mutex
}

// NewMemoryService constructs a MemoryService anchored to homeDir via os.OpenRoot.
func NewMemoryService(db *dal.DBPair, homeDir string, logger *slog.Logger) (*MemoryService, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	sandbox, err := newRootSandbox(homeDir)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &MemoryService{
		db:           db,
		sandbox:      sandbox,
		maxSnapshots: DefaultMaxTidySnapshots,
		logger:       logger,
		botLocks:     make(map[string]*sync.Mutex),
	}, nil
}

// SetMaxSnapshots overrides the number of retained tidy snapshots per Bot (minimum 1).
func (s *MemoryService) SetMaxSnapshots(max int) {
	if max >= 1 {
		s.maxSnapshots = max
	}
}

func (s *MemoryService) botLock(botID string) *sync.Mutex {
	return s.scopeLock("bot:" + botID)
}

func (s *MemoryService) projectLock(projectID string) *sync.Mutex {
	return s.scopeLock("project:" + projectID)
}

func (s *MemoryService) scopeLock(key string) *sync.Mutex {
	s.locksMu.Lock()
	defer s.locksMu.Unlock()
	mu, ok := s.botLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		s.botLocks[key] = mu
	}
	return mu
}

// ForgetBot releases the in-memory per-bot mutex after a Bot is hard-deleted.
func (s *MemoryService) ForgetBot(botID string) {
	s.locksMu.Lock()
	delete(s.botLocks, "bot:"+botID)
	s.locksMu.Unlock()
}

func botRootRel(botID string) (string, error) {
	safeID, err := ValidateSafeSegment(botID, "bot_id")
	if err != nil {
		return "", err
	}
	return "bots/" + safeID, nil
}

func projectMemRel(projectID string) (string, error) {
	safePID, err := ValidateSafeSegment(projectID, "project_id")
	if err != nil {
		return "", err
	}
	return "projects/" + safePID + "/memory", nil
}

// GetMemoryStats collects lightweight topic, manual, problem, inferred, and
// latest tidy run statistics without loading topic bodies.
func (s *MemoryService) GetMemoryStats(ctx context.Context, botID string) (MemoryStats, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return MemoryStats{}, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return MemoryStats{}, err
	}
	topics, problems, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", true)
	if err != nil {
		return MemoryStats{}, err
	}
	manualCount := 0
	for _, t := range topics {
		if t.Maintenance == MemoryMaintenanceManual {
			manualCount++
		}
	}
	inferredCount, err := countInferredFilesInSandbox(s.sandbox, rootRel+"/memory/inferred")
	if err != nil {
		return MemoryStats{}, err
	}
	latestRun, hasLatest, err := s.latestTidyRun(ctx, botID)
	if err != nil {
		return MemoryStats{}, err
	}
	var latest *MemoryTidyRunView
	if hasLatest {
		latest = &latestRun
	}
	return MemoryStats{
		TopicCount:       len(topics),
		ManualTopicCount: manualCount,
		ProblemCount:     len(problems),
		InferredCount:    inferredCount,
		LastTidyRun:      latest,
	}, nil
}

// ListBotMemory returns a cursor-paginated listing of a Bot's memory topics.
func (s *MemoryService) ListBotMemory(
	ctx context.Context,
	botID, cursor string,
	limit int,
	includeManual bool,
) (*MemoryListView, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	topics, problems, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", includeManual)
	if err != nil {
		return nil, err
	}
	allItems := make([]MemoryTopicItem, len(topics))
	for i, t := range topics {
		allItems[i] = toMemoryTopicItem(t, MemoryURI(botID, t.Name))
	}
	page, nextCursor, hasMore, err := paginateTopicItems(allItems, cursor, limit)
	if err != nil {
		return nil, err
	}
	inferredCount, err := countInferredFilesInSandbox(s.sandbox, rootRel+"/memory/inferred")
	if err != nil {
		return nil, err
	}
	latestRun, hasLatest, err := s.latestTidyRun(ctx, botID)
	if err != nil {
		return nil, err
	}
	var latest *MemoryTidyRunView
	if hasLatest {
		latest = &latestRun
	}
	if problems == nil {
		problems = []MemoryProblemItem{}
	}
	return &MemoryListView{
		BotID:         botID,
		Items:         page,
		NextCursor:    nextCursor,
		HasMore:       hasMore,
		Problems:      problems,
		InferredCount: inferredCount,
		LatestTidyRun: latest,
	}, nil
}

// GetBotTopic reads a single Bot memory topic file via os.OpenRoot.
func (s *MemoryService) GetBotTopic(ctx context.Context, botID, topic string) (*MemoryTopicDetail, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	parsed, err := readTopicInSandboxDir(s.sandbox, rootRel+"/memory", topic)
	if err != nil {
		return nil, err
	}
	d := toMemoryTopicDetail(parsed, MemoryURI(botID, parsed.Name))
	return &d, nil
}

// PutBotTopic creates or updates a Bot memory topic under optimistic locking
// and atomically synchronizes both memory/MEMORY.md and top-level MEMORY.md.
func (s *MemoryService) PutBotTopic(ctx context.Context, botID, topic string, in PutTopicInput) (*MemoryTopicDetail, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	if _, err := s.EnsureBotLayout(ctx, botID, ""); err != nil {
		return nil, err
	}

	mu := s.botLock(botID)
	mu.Lock()
	loaded, _, wErr := writeTopicInSandboxDir(s.sandbox, rootRel+"/memory", TopicDraft{
		Name:        topic,
		Description: in.Description,
		Type:        in.Type,
		Body:        in.Body,
		Maintenance: in.Maintenance,
	}, in.ExpectedRevision, false)
	if wErr == nil {
		_, wErr = rebuildIndexInSandboxDir(s.sandbox, rootRel+"/memory", rootRel+"/"+MemoryIndexFilename)
	}
	mu.Unlock()
	if wErr != nil {
		return nil, wErr
	}

	d := toMemoryTopicDetail(loaded, MemoryURI(botID, topic))
	return &d, nil
}

// DeleteBotTopic removes a Bot memory topic under optimistic revision locking
// and rebuilds MEMORY.md.
func (s *MemoryService) DeleteBotTopic(ctx context.Context, botID, topic, expectedRevision string) error {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return err
	}
	if err := ValidateTopicName(topic); err != nil {
		return err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return err
	}

	mu := s.botLock(botID)
	mu.Lock()
	err = deleteTopicInSandboxDir(s.sandbox, rootRel+"/memory", topic, expectedRevision, false)
	if err == nil {
		_, err = rebuildIndexInSandboxDir(s.sandbox, rootRel+"/memory", rootRel+"/"+MemoryIndexFilename)
	}
	mu.Unlock()
	return err
}

// ListProjectMemory returns a cursor-paginated listing of shared project memory topics.
func (s *MemoryService) ListProjectMemory(
	ctx context.Context,
	projectID, cursor string,
	limit int,
	includeManual bool,
) (*ProjectMemoryListView, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}
	topics, problems, err := listTopicsInSandboxDir(s.sandbox, memRel, includeManual)
	if err != nil {
		return nil, err
	}
	allItems := make([]MemoryTopicItem, len(topics))
	for i, t := range topics {
		allItems[i] = toMemoryTopicItem(t, ProjectMemoryURI(projectID, t.Name))
	}
	page, nextCursor, hasMore, err := paginateTopicItems(allItems, cursor, limit)
	if err != nil {
		return nil, err
	}
	if problems == nil {
		problems = []MemoryProblemItem{}
	}
	return &ProjectMemoryListView{
		ProjectID:  projectID,
		Items:      page,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Problems:   problems,
	}, nil
}

// GetProjectTopic reads a single shared project memory topic via os.OpenRoot.
func (s *MemoryService) GetProjectTopic(ctx context.Context, projectID, topic string) (*MemoryTopicDetail, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}
	parsed, err := readTopicInSandboxDir(s.sandbox, memRel, topic)
	if err != nil {
		return nil, err
	}
	d := toMemoryTopicDetail(parsed, ProjectMemoryURI(projectID, parsed.Name))
	return &d, nil
}

// PutProjectTopic creates or updates a shared project memory topic via os.OpenRoot.
func (s *MemoryService) PutProjectTopic(ctx context.Context, projectID, topic string, in PutTopicInput) (*MemoryTopicDetail, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}

	mu := s.projectLock(projectID)
	mu.Lock()
	defer mu.Unlock()

	if err := s.sandbox.ensureDir(memRel); err != nil {
		return nil, err
	}
	loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, TopicDraft{
		Name:        topic,
		Description: in.Description,
		Type:        in.Type,
		Body:        in.Body,
		Maintenance: in.Maintenance,
	}, in.ExpectedRevision, false)
	if err != nil {
		return nil, err
	}
	if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, ""); err != nil {
		return nil, err
	}
	d := toMemoryTopicDetail(loaded, ProjectMemoryURI(projectID, topic))
	return &d, nil
}

// DeleteProjectTopic deletes a shared project memory topic under optimistic locking.
func (s *MemoryService) DeleteProjectTopic(ctx context.Context, projectID, topic, expectedRevision string) error {
	if err := s.requireProject(ctx, projectID); err != nil {
		return err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return err
	}

	mu := s.projectLock(projectID)
	mu.Lock()
	defer mu.Unlock()

	if err := deleteTopicInSandboxDir(s.sandbox, memRel, topic, expectedRevision, false); err != nil {
		return err
	}
	_, err = rebuildIndexInSandboxDir(s.sandbox, memRel, "")
	return err
}

func (s *MemoryService) requireBot(ctx context.Context, botID string) (*model.Bot, error) {
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, fmt.Errorf("lookup bot %q: %w", botID, err)
	}
	return row, nil
}

func (s *MemoryService) requireProject(ctx context.Context, projectID string) error {
	_, err := s.db.ReaderQuery.Project.WithContext(ctx).Where(s.db.ReaderQuery.Project.ID.Eq(projectID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Project %q was not found.", projectID))
		}
		return fmt.Errorf("lookup project %q: %w", projectID, err)
	}
	return nil
}

func toMemoryTopicItem(p *parsedTopicFile, uri string) MemoryTopicItem {
	return MemoryTopicItem{
		URI:         uri,
		Name:        p.Name,
		Description: p.Description,
		Type:        p.Type,
		Maintenance: p.Maintenance,
		Revision:    p.Revision,
		UpdatedAt:   p.UpdatedAt,
	}
}

func toMemoryTopicDetail(p *parsedTopicFile, uri string) MemoryTopicDetail {
	return MemoryTopicDetail{
		MemoryTopicItem: toMemoryTopicItem(p, uri),
		Body:            p.Body,
	}
}
