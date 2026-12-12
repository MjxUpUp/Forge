package checklog

// IsRhythmEscape reports whether one entry is an escape-hatch row for a rhythm-class gate
// (work-activity and the like). It uses the same fixed-prefix list as the evidence bucketing
// (isRhythmEscapeHatch), so the two never drift apart.
//
// IsRhythmEscape 报告一条记录是否为节奏门禁的逃生记录（work-activity 等）。判定与证据
// 分桶用的是同一份固定开头清单（见 isRhythmEscapeHatch）。
//
// 交付单据此决定哪些逃生记录不产「逃生债」行：节奏门禁不替代任何验证声明，免掉它不欠
// 验证债。导出这一个谓词，是为了让分桶与交付单共用一份判定，而不是各抄一张清单——
// 没有结构化门禁名（escape.gate）的旧记录只有按记录文本才认得出来。
func IsRhythmEscape(e *Entry) bool {
	return e != nil && e.Check == CheckEscapeHatch && isRhythmEscapeHatch(e.Detail)
}
