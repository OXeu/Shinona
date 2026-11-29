package sqlstore

const revisionOwnerExistsSQL = "EXISTS (SELECT 1 FROM users WHERE id = %s.owner_id)"

type revisionTrigger struct {
	table   string
	columns []string
	insert  string
	delete  string
	update  string
}

func revisionTriggers() []revisionTrigger {
	return []revisionTrigger{
		{
			table:   "agent_sessions",
			columns: []string{"owner_id", "project_id", "id", "title", "custom_title", "turn_count", "updated_at", "pinned", "read_through", "archived_at"},
		},
		{
			table:   "projects",
			columns: []string{"owner_id", "id", "name"},
		},
		{
			table:   "runs",
			columns: []string{"owner_id", "session_id", "status"},
			insert:  "NEW.status IN ('QUEUED','RUNNING')",
			delete:  "OLD.status IN ('QUEUED','RUNNING')",
			update: `(NEW.status IN ('QUEUED','RUNNING')) <> (OLD.status IN ('QUEUED','RUNNING'))
				OR ((NEW.status IN ('QUEUED','RUNNING') OR OLD.status IN ('QUEUED','RUNNING'))
					AND (NOT (NEW.owner_id %s OLD.owner_id) OR NOT (NEW.session_id %s OLD.session_id)))`,
		},
	}
}
