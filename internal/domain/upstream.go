package domain

import "time"

// 外部サービスへの要求の時間と回数。ADR-014 の5節（FishingConditionsApp の docs/adr/014-error-response-contract.md）。
const (
	UpstreamRequestTimeout = 10 * time.Second // 利用者の1要求の全体。何回呼んでも、並列に呼んでも、これを分け合う
	UpstreamAttemptTimeout = 3 * time.Second  // 1回の GET。本文の読み取りを含む
	UpstreamMaxAttempts    = 3                // 初回を含む
	UpstreamFirstBackoff   = 200 * time.Millisecond
	UpstreamSecondBackoff  = 500 * time.Millisecond
	// UpstreamJitter は待ち時間に足すばらつき。ADR に幅の決まりが無いので、±20% とした（3秒×3回＋最大 0.84秒 で10秒に収まる）。
	UpstreamJitter = 0.2
)
