package sqlstore

import (
	"context"
	"encoding/json"
	"errors"

	"gorm.io/gorm"

	"github.com/OXeu/shinona/internal/run"
)

type exportTurnRef struct {
	ID   string
	Size int64
}

func (r *ConversationStore) StreamTranscript(ctx context.Context, owner, id string, write func(run.TranscriptStream) error) error {
	var stream run.TranscriptStream
	var refs []exportTurnRef
	var pending []transcriptRow
	err := r.read.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var record sessionRow
		err := withActivity(sessionScope(tx, owner)).First(&record, "id = ?", id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		session := describeSession(record)
		stream.Session = &session

		// Completed contents are immutable. Capture membership, ordering and
		// mutable turns together, then release the transaction before writing.
		turns := func() *gorm.DB { return conversationTurns(tx, owner, id) }
		refs, err = readExportMetadata(turns, &stream)
		if err != nil || !session.Active {
			return err
		}
		err = transcriptQuery(turns()).Where("status IN ?", activeRunStatuses).Order("sequence").Find(&pending).Error
		if err != nil {
			return err
		}
		return hydrateTranscriptSteering(tx, pending, nil)
	})
	if err != nil {
		return err
	}
	if stream.Session == nil {
		return write(stream)
	}

	frozen := make(map[string]transcriptRow, len(pending))
	for _, turn := range pending {
		frozen[turn.Run.ID] = turn
		if turn.Run.Status == run.Running && stream.RunningRevision == "" {
			stream.RunningRevision = run.Run(turn.Run).DatabaseRevision()
		}
	}
	db := r.read.WithContext(ctx)
	stream.Next = func() ([]run.Run, error) {
		if len(refs) == 0 {
			return nil, nil
		}
		count := exportBatchSize(refs)
		batch := refs[:count]
		refs = refs[count:]
		query := db.Model(&row{}).Where("owner_id = ? AND session_id = ?", owner, id)
		return readExportBatch(ctx, query, batch, frozen)
	}
	return write(stream)
}

func readExportMetadata(turns func() *gorm.DB, stream *run.TranscriptStream) ([]exportTurnRef, error) {
	// Read the stored size without fetching turn bodies, including MySQL off-page data.
	const columns = "id, " + transcriptStoredBytes + " AS size"
	var refs []exportTurnRef
	if err := turns().Select(columns).Order("sequence ASC, id ASC").Limit(run.MaxTranscriptExportTurns + 1).Find(&refs).Error; err != nil {
		return nil, err
	}
	if len(refs) > run.MaxTranscriptExportTurns {
		return nil, run.ErrTranscriptExportLimit
	}
	if len(refs) == 0 {
		return nil, nil
	}
	stream.HeadID, stream.TurnCount = refs[len(refs)-1].ID, len(refs)
	var latest struct{ Payload []byte }
	if err := turns().Select("payload").Take(&latest, "id = ?", stream.HeadID).Error; err != nil {
		return nil, err
	}
	var payload run.Payload
	if len(latest.Payload) != 0 {
		if err := json.Unmarshal(latest.Payload, &payload); err != nil {
			return nil, err
		}
	}
	stream.LastOptions = &payload.Options
	return refs, nil
}

func exportBatchSize(refs []exportTurnRef) int {
	// Allow a large individual turn to be exported on its own. The wire
	// limit still applies to the entire export, including that turn.
	count, remaining := 1, transcriptBatchBytes-refs[0].Size
	for count < min(run.TranscriptPageSize, len(refs)) && refs[count].Size <= remaining {
		remaining -= refs[count].Size
		count++
	}
	return count
}

func readExportBatch(ctx context.Context, query *gorm.DB, batch []exportTurnRef, frozen map[string]transcriptRow) ([]run.Run, error) {
	turns := make(map[string]transcriptRow, len(batch))
	completed := make([]string, 0, len(batch))
	for _, ref := range batch {
		if turn, ok := frozen[ref.ID]; ok {
			turns[ref.ID] = turn
		} else {
			completed = append(completed, ref.ID)
		}
	}
	if len(completed) != 0 {
		var records []transcriptRow
		if err := transcriptQuery(query).Where("id IN ?", completed).Find(&records).Error; err != nil {
			return nil, err
		}
		for _, row := range records {
			turns[row.Run.ID] = row
		}
	}
	if len(turns) != len(batch) {
		return nil, errors.New("a transcript turn was deleted during the export")
	}
	ordered := make([]transcriptRow, len(batch))
	for i, ref := range batch {
		ordered[i] = turns[ref.ID]
	}
	return decodeTranscriptRows(ctx, ordered)
}
