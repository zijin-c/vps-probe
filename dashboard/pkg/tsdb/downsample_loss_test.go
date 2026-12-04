package tsdb

import (
	"testing"
	"time"
)

// 一个桶里 10 次检测失败 1 次：多数成功所以 Status 仍为 1，但 Loss 记为 10%，
// 汇总里 TotalDown 按真实次数计。
func TestDownsampleKeepsSparseLoss(t *testing.T) {
	var points []rawDataPoint
	for i := 0; i < 10; i++ {
		var status float64 = 1
		if i == 3 {
			status = 0
		}
		points = append(points, rawDataPoint{timestamp: int64(i) * 1000, status: status, hasStatus: true})
	}
	points = append(points, rawDataPoint{timestamp: 9500, value: 42, hasDelay: true})

	s := calculateStats(points, time.Minute)
	if s.TotalUp != 9 || s.TotalDown != 1 {
		t.Fatalf("totals = %d up / %d down, want 9 / 1", s.TotalUp, s.TotalDown)
	}
	if len(s.DataPoints) != 1 {
		t.Fatalf("got %d buckets, want 1", len(s.DataPoints))
	}
	p := s.DataPoints[0]
	if p.Status != 1 || p.Loss < 9.99 || p.Loss > 10.01 || p.Delay != 42 {
		t.Fatalf("bucket = %+v, want status 1, loss 10, delay 42", p)
	}
}
