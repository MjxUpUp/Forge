package tasktypes

// TaskEvidence 是任务完成时的事实清单：不合成、不加权、不给等级。
// 每个字段都能回到一次可审计的事件（判据实跑、红快照、评审轮次、逃生舱）。
type TaskEvidence struct {
	Criteria       int `json:"criteria"`
	CriteriaPassed int `json:"criteria_passed"`
	RedFirstTrials int `json:"red_first_trials,omitempty"`
	RedFirstClosed int `json:"red_first_closed,omitempty"`
	// RedFirstExcused 是其中因任务设置了先失败证明的豁免而不计入尝试数的红记录数。
	// 这些记录没有跑到测试，不是有效的先失败证明；单独列出，读记录的人才知道
	// 「先失败证明 N 条」里不包含它们。
	RedFirstExcused int      `json:"red_first_excused,omitempty"`
	ReviewRounds    int      `json:"review_rounds,omitempty"`
	ReviewScore     *int     `json:"review_score,omitempty"`
	Escapes         int      `json:"escapes,omitempty"`
	UntestedAreas   []string `json:"untested_areas,omitempty"`
	RemainingRisks  []string `json:"remaining_risks,omitempty"`
}
