package models

// RedactRequest selects text without retaining it in an idempotency record.
type RedactRequest struct {
	Match                 string `json:"match"`
	Regex                 bool   `json:"regex,omitempty"`
	DryRun                bool   `json:"dry_run,omitempty"`
	ExpectedTotal         *int   `json:"expected_total,omitempty"`
	OverwritePendingEdits bool   `json:"overwrite_pending_edits,omitempty"`
}

type RedactResult struct {
	DryRun        bool              `json:"dry_run"`
	Ref           string            `json:"ref"`
	Marker        string            `json:"marker"`
	Total         int               `json:"total"`
	Counts        map[string]int    `json:"counts"`
	Unscannable   RedactUnscannable `json:"unscannable"`
	SlugChanged   bool              `json:"slug_changed"`
	OtherItems    *RedactOtherItems `json:"other_items,omitempty"`
	ActivityID    string            `json:"activity_id,omitempty"`
	CascadedRefs  []string          `json:"cascaded_refs"`
	ResiduePurged bool              `json:"residue_purged"`
	Seq           int64             `json:"-"`
}

type RedactUnscannable struct {
	OpLogRows    int `json:"op_log_rows"`
	SetAsideRows int `json:"set_aside_rows"`
	Attachments  int `json:"attachments"`
}

type RedactOtherItems struct {
	Count int      `json:"count"`
	Refs  []string `json:"refs"`
}
