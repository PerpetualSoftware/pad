package models

// LegalNotice describes an operator-published notice of privacy policy and
// terms changes shown once per account until dismissed.
type LegalNotice struct {
	Version            string   `json:"version"`
	Documents          []string `json:"documents"`
	Summary            string   `json:"summary"`
	EffectiveDate      string   `json:"effective_date"`
	PrivacyURL         string   `json:"privacy_url"`
	TermsURL           string   `json:"terms_url"`
	PrivacyPreviousURL string   `json:"privacy_previous_url,omitempty"`
	TermsPreviousURL   string   `json:"terms_previous_url,omitempty"`
	DPAURL             string   `json:"dpa_url,omitempty"`
	SubprocessorsURL   string   `json:"subprocessors_url,omitempty"`
	PublishedAt        string   `json:"published_at"`
}

// LegalNoticeSeen records when an account dismissed a specific notice version.
type LegalNoticeSeen struct {
	Version string `json:"version"`
	SeenAt  string `json:"seen_at"`
}
