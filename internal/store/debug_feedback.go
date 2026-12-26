package store

import (
	"context"
	"fmt"
	"time"
)

// DebugFeedback is the human verdict on one model call, used to find prompt
// and quality trends in the debug view.
type DebugFeedback struct {
	CallID    string    `json:"call_id"`
	Rating    string    `json:"rating"`
	Tags      []string  `json:"tags"`
	Note      string    `json:"note"`
	UpdatedAt time.Time `json:"updated_at"`
}

type debugFeedbackRow struct {
	CallID    string    `json:"call_id"`
	Rating    string    `json:"rating"`
	Tags      []string  `json:"tags"`
	Note      string    `json:"note"`
	UpdatedAt time.Time `json:"updated_at"`
}

// DebugFeedbackFor loads feedback for the given call IDs in one query.
func (s *Store) DebugFeedbackFor(ctx context.Context, callIDs []string) (map[string]DebugFeedback, error) {
	out := make(map[string]DebugFeedback, len(callIDs))
	if len(callIDs) == 0 {
		return out, nil
	}
	rows, err := list[debugFeedbackRow](ctx, s.db, `
		SELECT call_id, rating, tags, note, updated_at
		FROM debug_feedback WHERE call_id IN $callIDs;`, map[string]any{"callIDs": callIDs})
	if err != nil {
		return nil, fmt.Errorf("读取 debug_feedback 失败: %w", err)
	}
	for _, r := range rows {
		tags := r.Tags
		if tags == nil {
			tags = []string{}
		}
		out[r.CallID] = DebugFeedback{
			CallID:    r.CallID,
			Rating:    r.Rating,
			Tags:      tags,
			Note:      r.Note,
			UpdatedAt: r.UpdatedAt,
		}
	}
	return out, nil
}

// SaveDebugFeedback upserts feedback for a call, or deletes it when rating is
// empty so clearing a verdict also clears its tags and note.
func (s *Store) SaveDebugFeedback(ctx context.Context, fb DebugFeedback) error {
	if fb.Rating == "" {
		if _, err := list[debugFeedbackRow](ctx, s.db, `DELETE debug_feedback WHERE call_id = $callID;`, map[string]any{"callID": fb.CallID}); err != nil {
			return fmt.Errorf("清除 debug_feedback 失败: %w", err)
		}
		return nil
	}
	tags := fb.Tags
	if tags == nil {
		tags = []string{}
	}
	updatedAt := fb.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	if _, err := list[debugFeedbackRow](ctx, s.db, `
		UPSERT debug_feedback SET call_id = $callID, rating = $rating,
			tags = $tags, note = $note, updated_at = $updatedAt
		WHERE call_id = $callID;`, map[string]any{
		"callID":    fb.CallID,
		"rating":    fb.Rating,
		"tags":      tags,
		"note":      fb.Note,
		"updatedAt": updatedAt,
	}); err != nil {
		return fmt.Errorf("写入 debug_feedback 失败: %w", err)
	}
	return nil
}
