package codingagent

import "strings"

// ReviewLedgerSummary aggregates the metrics that can be derived from review
// ledger entries alone (§14.8): same-model rate, trigger counts, fallback rate,
// issue detection, issue adoption and per-trigger duration. Cost/token columns
// are intentionally absent until the ledger carries provider usage.
type ReviewLedgerSummary struct {
	Entries              int                   `json:"entries"`
	ByTrigger            map[string]int        `json:"by_trigger"`
	ByVerdict            map[ReviewVerdict]int `json:"by_verdict"`
	Reviewed             int                   `json:"reviewed"`
	SameModel            int                   `json:"same_model"`
	SameModelRate        float64               `json:"same_model_rate"`
	Unreviewed           int                   `json:"unreviewed"`
	Fallback             int                   `json:"fallback"`
	FallbackRate         float64               `json:"fallback_rate"`
	Issues               int                   `json:"issues"`
	IssueEntries         int                   `json:"issue_entries"`
	IssueDetectionRate   float64               `json:"issue_detection_rate"`
	IssuesWithReply      int                   `json:"issues_with_disposition"`
	IssuesAdopted        int                   `json:"issues_adopted"`
	IssueAdoptionRate    float64               `json:"issue_adoption_rate"`
	UnresolvedIssues     int                   `json:"unresolved_issues"`
	AvgDurationMS        int64                 `json:"avg_duration_ms"`
	AvgDurationByTrigger map[string]int64      `json:"avg_duration_by_trigger_ms"`
}

func reviewRate(n, total int) float64 {
	if total <= 0 {
		return 0
	}
	return float64(n) / float64(total)
}

func reviewDispositionIsAdopt(action string) bool {
	return ReviewDispositionIsAdopted(action)
}

// SummarizeReviewLedger computes the ledger-derived review metrics. Each entry
// is normalized first so the same-model invariant holds before counting, and
// malformed/unknown verdicts fall into unreviewed rather than pass rates.
func SummarizeReviewLedger(entries []ReviewLedgerEntry) ReviewLedgerSummary {
	sum := ReviewLedgerSummary{
		Entries:              len(entries),
		ByTrigger:            map[string]int{},
		ByVerdict:            map[ReviewVerdict]int{},
		AvgDurationByTrigger: map[string]int64{},
	}
	totalDuration := int64(0)
	durationCount := 0
	triggerDuration := map[string]int64{}
	triggerDurationCount := map[string]int{}
	for _, raw := range entries {
		e := raw.Normalize()
		if e.Trigger != "" {
			sum.ByTrigger[e.Trigger]++
		}
		sum.ByVerdict[e.Verdict]++
		if e.SameModel {
			sum.SameModel++
		}
		if e.FallbackTo != "" || e.FallbackFrom != "" {
			sum.Fallback++
		}
		if e.DurationMS > 0 {
			totalDuration += e.DurationMS
			durationCount++
			if e.Trigger != "" {
				triggerDuration[e.Trigger] += e.DurationMS
				triggerDurationCount[e.Trigger]++
			}
		}
		switch e.Verdict {
		case ReviewVerdictPass, ReviewVerdictSelfCheck, ReviewVerdictIssues, ReviewVerdictNotPassed:
			sum.Reviewed++
		case ReviewVerdictUnreviewed:
			sum.Unreviewed++
		}
		if len(e.Issues) > 0 {
			sum.IssueEntries++
			sum.Issues += len(e.Issues)
			ids := map[string]bool{}
			for _, issue := range e.Issues {
				if id := strings.TrimSpace(issue.ID); id != "" {
					ids[id] = true
				}
			}
			answered := map[string]bool{}
			for _, d := range e.Disposition {
				id := strings.TrimSpace(d.IssueID)
				if id == "" || !ids[id] || answered[id] {
					continue
				}
				if strings.TrimSpace(d.Action) == "" {
					continue
				}
				answered[id] = true
				sum.IssuesWithReply++
				if reviewDispositionIsAdopt(d.Action) {
					sum.IssuesAdopted++
				}
			}
			sum.UnresolvedIssues += len(UnresolvedReviewIssues(e))
		}
	}
	sum.SameModelRate = reviewRate(sum.SameModel, sum.Entries)
	sum.FallbackRate = reviewRate(sum.Fallback, sum.Entries)
	sum.IssueDetectionRate = reviewRate(sum.IssueEntries, sum.Reviewed)
	sum.IssueAdoptionRate = reviewRate(sum.IssuesAdopted, sum.Issues)
	if durationCount > 0 {
		sum.AvgDurationMS = totalDuration / int64(durationCount)
	}
	for trigger, total := range triggerDuration {
		if n := triggerDurationCount[trigger]; n > 0 {
			sum.AvgDurationByTrigger[trigger] = total / int64(n)
		}
	}
	return sum
}
