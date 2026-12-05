package sqlstore

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/OXeu/shinona/internal/pinagent"
	"github.com/OXeu/shinona/internal/run"
)

// PinAgentStore persists Pin Agents and their A2A, webhook, and automation records.
type PinAgentStore struct{ pools }

var (
	_ pinagent.AgentStore   = (*PinAgentStore)(nil)
	_ pinagent.PeerStore    = (*PinAgentStore)(nil)
	_ pinagent.TaskStore    = (*PinAgentStore)(nil)
	_ pinagent.WebhookStore = (*PinAgentStore)(nil)
)

type pinAgentRow struct {
	ID             string `gorm:"primaryKey"`
	OwnerID        string
	SessionID      string
	Name           string
	Description    string
	SystemPrompt   string
	Model          string
	Thinking       string
	EnabledTools   []string `gorm:"serializer:json"`
	EnabledPlugins []string `gorm:"serializer:json"`
	MCPServers     []string `gorm:"serializer:json"`
	A2ATokenHash   string   `gorm:"column:a2a_token_hash"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (pinAgentRow) TableName() string { return "pin_agents" }

type pinAgentSummary struct {
	Record      pinAgentRow `gorm:"embedded"`
	ProjectID   string
	TurnCount   int
	ReadThrough int
	Active      bool
}

func (s pinAgentSummary) agent() pinagent.Agent {
	record := s.Record
	return pinagent.Agent{
		ID: record.ID, OwnerID: record.OwnerID, SessionID: record.SessionID, ProjectID: s.ProjectID,
		Name: record.Name, Description: record.Description, SystemPrompt: record.SystemPrompt,
		Model: record.Model, Thinking: record.Thinking, EnabledTools: record.EnabledTools,
		EnabledPlugins: record.EnabledPlugins, MCPServers: record.MCPServers, A2ATokenHash: record.A2ATokenHash,
		Active: s.Active, Unread: !s.Active && s.TurnCount > s.ReadThrough, TurnCount: s.TurnCount,
		CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
	}
}

func pinAgentSummaries(db *gorm.DB, ownerID string) *gorm.DB {
	return pinAgentSummaryQuery(db).Where("pin_agents.owner_id = ?", ownerID)
}

func pinAgentSummaryQuery(db *gorm.DB) *gorm.DB {
	return db.Model(&pinAgentRow{}).
		Joins("JOIN agent_sessions AS s ON s.owner_id = pin_agents.owner_id AND s.id = pin_agents.session_id").
		Where("s.archived_at IS NULL").
		Select(`pin_agents.*, s.project_id, s.turn_count, s.read_through, EXISTS (
			SELECT 1 FROM runs WHERE session_id = s.id AND status IN ?
		) AS active`, activeRunStatuses)
}

func (r *PinAgentStore) ListPinAgents(ctx context.Context, ownerID string) ([]pinagent.Agent, error) {
	var records []pinAgentSummary
	err := pinAgentSummaries(r.read.WithContext(ctx), ownerID).Order("pin_agents.updated_at DESC, pin_agents.id DESC").Find(&records).Error
	if err != nil {
		return nil, err
	}
	agents := make([]pinagent.Agent, len(records))
	for i, record := range records {
		agents[i] = record.agent()
	}
	return agents, nil
}

func (r *PinAgentStore) GetPinAgent(ctx context.Context, ownerID, id string) (pinagent.Agent, error) {
	return readPinAgent(pinAgentSummaries(r.read.WithContext(ctx), ownerID).Where("pin_agents.id = ?", id))
}

func (r *PinAgentStore) GetPinAgentBySession(ctx context.Context, ownerID, sessionID string) (pinagent.Agent, error) {
	return readPinAgent(pinAgentSummaries(r.read.WithContext(ctx), ownerID).Where("pin_agents.session_id = ?", sessionID))
}

func (r *PinAgentStore) GetPinAgentByA2ATokenHash(ctx context.Context, id, tokenHash string) (pinagent.Agent, error) {
	agent, err := readPinAgent(pinAgentSummaryQuery(r.read.WithContext(ctx)).Where("pin_agents.id = ?", id))
	if err != nil {
		return pinagent.Agent{}, err
	}
	if agent.A2ATokenHash == "" || subtle.ConstantTimeCompare([]byte(agent.A2ATokenHash), []byte(tokenHash)) != 1 {
		return pinagent.Agent{}, pinagent.ErrUnauthorized
	}
	return agent, nil
}

func readPinAgent(query *gorm.DB) (pinagent.Agent, error) {
	var record pinAgentSummary
	if err := query.Take(&record).Error; err != nil {
		return pinagent.Agent{}, pinRecordError(err)
	}
	return record.agent(), nil
}

func (r *PinAgentStore) CreatePinAgent(ctx context.Context, agent pinagent.Agent) (pinagent.Agent, error) {
	if agent.ID == "" || agent.OwnerID == "" || agent.SessionID == "" || !validPinAgentName(agent.Name) {
		return pinagent.Agent{}, pinagent.ErrInvalid
	}
	now := time.Now().UTC()
	record := pinAgentRow{
		ID: agent.ID, OwnerID: agent.OwnerID, SessionID: agent.SessionID,
		Name: agent.Name, Description: agent.Description, SystemPrompt: agent.SystemPrompt, Model: agent.Model, Thinking: agent.Thinking,
		EnabledTools: append([]string{}, agent.EnabledTools...), EnabledPlugins: append([]string{}, agent.EnabledPlugins...),
		MCPServers:   append([]string{}, agent.MCPServers...),
		A2ATokenHash: agent.A2ATokenHash, CreatedAt: now, UpdatedAt: now,
	}
	var created pinagent.Agent
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		if agent.NewProjectName != "" {
			if agent.ProjectID == "" {
				return pinagent.ErrInvalid
			}
			project := projectRow{ID: agent.ProjectID, OwnerID: agent.OwnerID, Name: agent.NewProjectName}
			result := tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{{Name: "owner_id"}, {Name: "name"}}, DoNothing: true,
			}).Create(&project)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return run.ErrProjectExists
			}
		} else if err := ensurePinProject(tx, agent.OwnerID, agent.ProjectID); err != nil {
			return err
		}
		session := sessionRow{
			ID: agent.SessionID, OwnerID: agent.OwnerID, ProjectID: agent.ProjectID, Title: agent.Name,
			CustomTitle: true, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&session).Error; err != nil {
			return err
		}
		if err := tx.Create(&record).Error; err != nil {
			return err
		}
		var err error
		created, err = readPinAgent(pinAgentSummaries(tx, agent.OwnerID).Where("pin_agents.id = ?", agent.ID))
		created.NewProjectName = agent.NewProjectName
		return err
	})
	return created, pinWriteError(r.db, err)
}

func ensurePinProject(tx *gorm.DB, ownerID, projectID string) error {
	err := lockProject(tx, ownerID, projectID)
	if !errors.Is(err, run.ErrProject) {
		return err
	}
	if projectID != "" {
		return pinagent.ErrNotFound
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&projectRow{OwnerID: ownerID}).Error
}

func validPinAgentName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= 191
}

func (r *PinAgentStore) UpdatePinAgent(ctx context.Context, ownerID, id string, draft pinagent.AgentDraft) (pinagent.Agent, error) {
	if draft.Name != nil && !validPinAgentName(*draft.Name) {
		return pinagent.Agent{}, pinagent.ErrInvalid
	}
	var updated pinagent.Agent
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		session, err := lockPinSession(tx, ownerID, id)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := updatePinSession(tx, session, draft, now); err != nil {
			return err
		}
		if err := updatePinConfig(tx, ownerID, id, draft, now); err != nil {
			return err
		}
		updated, err = readPinAgent(pinAgentSummaries(tx, ownerID).Where("pin_agents.id = ?", id))
		return err
	})
	return updated, pinWriteError(r.db, err)
}

func updatePinSession(tx *gorm.DB, session sessionRow, draft pinagent.AgentDraft, now time.Time) error {
	updates := make(map[string]any)
	if draft.ProjectID != nil && *draft.ProjectID != session.ProjectID {
		if err := requireIdlePinSession(tx, session); err != nil {
			return err
		}
		if err := ensurePinProject(tx, session.OwnerID, *draft.ProjectID); err != nil {
			return err
		}
		updates["project_id"] = *draft.ProjectID
	}
	if draft.Name != nil && *draft.Name != session.Title {
		updates["title"] = *draft.Name
		updates["custom_title"] = true
	}
	if len(updates) == 0 {
		return nil
	}
	updates["updated_at"] = now
	return tx.Model(&session).UpdateColumns(updates).Error
}

func updatePinConfig(tx *gorm.DB, ownerID, id string, draft pinagent.AgentDraft, now time.Time) error {
	record := pinAgentRow{UpdatedAt: now}
	fields := []string{"UpdatedAt"}
	for _, field := range []struct {
		name  string
		draft *string
		value *string
	}{
		{"Name", draft.Name, &record.Name},
		{"Description", draft.Description, &record.Description},
		{"SystemPrompt", draft.SystemPrompt, &record.SystemPrompt},
		{"Model", draft.Model, &record.Model},
		{"Thinking", draft.Thinking, &record.Thinking},
	} {
		if field.draft != nil {
			*field.value = *field.draft
			fields = append(fields, field.name)
		}
	}
	for _, field := range []struct {
		name  string
		draft *[]string
		value *[]string
	}{
		{"EnabledTools", draft.EnabledTools, &record.EnabledTools},
		{"EnabledPlugins", draft.EnabledPlugins, &record.EnabledPlugins},
		{"MCPServers", draft.MCPServers, &record.MCPServers},
	} {
		if field.draft != nil {
			*field.value = append([]string{}, (*field.draft)...)
			fields = append(fields, field.name)
		}
	}
	return pinScope(tx.Model(&pinAgentRow{}), ownerID, id).Select(fields).UpdateColumns(&record).Error
}

func (r *PinAgentStore) RotatePinAgentA2AToken(ctx context.Context, ownerID, id, tokenHash string) (pinagent.Agent, error) {
	if tokenHash == "" {
		return pinagent.Agent{}, pinagent.ErrInvalid
	}
	var updated pinagent.Agent
	err := r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		if _, err := lockPinSession(tx, ownerID, id); err != nil {
			return err
		}
		err := pinScope(tx.Model(&pinAgentRow{}), ownerID, id).
			UpdateColumns(map[string]any{"a2a_token_hash": tokenHash, "updated_at": time.Now().UTC()}).Error
		if err != nil {
			return err
		}
		updated, err = readPinAgent(pinAgentSummaries(tx, ownerID).Where("pin_agents.id = ?", id))
		return err
	})
	return updated, err
}

func (r *PinAgentStore) DeletePinAgent(ctx context.Context, ownerID, id string) error {
	return r.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		session, err := lockPinSession(tx, ownerID, id)
		if err != nil {
			return err
		}
		if err := requireIdlePinSession(tx, session); err != nil {
			return err
		}
		return pinScope(tx, ownerID, session.ID).Delete(&sessionRow{}).Error
	})
}

func lockPinSession(tx *gorm.DB, ownerID, id string) (sessionRow, error) {
	// Turn admission takes the same lock before inserting any queued turns.
	var session sessionRow
	agent := pinScope(tx.Model(&pinAgentRow{}), ownerID, id).Select("session_id")
	err := lockRows(tx.Where("owner_id = ? AND id = (?)", ownerID, agent)).Take(&session).Error
	return session, pinRecordError(err)
}

func requireIdlePinSession(tx *gorm.DB, session sessionRow) error {
	var active int64
	if err := conversationTurns(tx, session.OwnerID, session.ID).
		Where("status IN ?", activeRunStatuses).Count(&active).Error; err != nil {
		return err
	}
	if active != 0 {
		return pinagent.ErrBusy
	}
	return nil
}

func pinScope(db *gorm.DB, ownerID, id string) *gorm.DB {
	return db.Where("owner_id = ? AND id = ?", ownerID, id)
}

func pinRecordError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return pinagent.ErrNotFound
	}
	return err
}

func pinWriteError(db *gorm.DB, err error) error {
	switch {
	case errors.Is(err, run.ErrProjectExists), errors.Is(err, run.ErrProjectName):
		return err
	case uniqueViolation(err):
		return pinagent.ErrConflict
	case foreignKeyViolation(db, err):
		return pinagent.ErrNotFound
	default:
		return err
	}
}

func pinDeleteResult(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return pinagent.ErrNotFound
	}
	return nil
}

func readPinRecord[T any](query *gorm.DB) (T, error) {
	var record T
	err := query.Take(&record).Error
	return record, pinRecordError(err)
}

func updatePinRecord[T any](ctx context.Context, p pools, ownerID, id string, updates map[string]any) (T, error) {
	var updated T
	err := p.coordinationTransaction(ctx, func(tx *gorm.DB) error {
		query := func() *gorm.DB { return pinScope(tx.Model(new(T)), ownerID, id) }
		var locked T
		if err := lockRows(query()).Select("id").Take(&locked).Error; err != nil {
			return pinRecordError(err)
		}
		updates["updated_at"] = time.Now().UTC()
		if err := query().UpdateColumns(updates).Error; err != nil {
			return err
		}
		var err error
		updated, err = readPinRecord[T](query())
		return err
	})
	return updated, pinWriteError(p.db, err)
}
