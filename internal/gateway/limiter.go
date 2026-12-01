package gateway

import (
	"sync"
	"sync/atomic"
	"time"
)

// NodeLimiter enforces per-node connection, dial-rate, and UDP PPS ceilings
// so domestic cloud hosts do not trigger outbound scan risk-control alerts.
type NodeLimiter struct {
	activeConns atomic.Int64
	maxActive   atomic.Int64

	dialMu     sync.Mutex
	dialTokens float64
	dialRate   float64
	dialLast   time.Time

	udpMu     sync.Mutex
	udpTokens float64
	udpRate   float64
	udpLast   time.Time
}

func NewNodeLimiter(maxActive, maxDialPerSec, maxUDPPPS int) *NodeLimiter {
	now := time.Now()
	l := &NodeLimiter{
		dialRate:   float64(maxInt(maxDialPerSec, 1)),
		dialTokens: float64(maxInt(maxDialPerSec, 1)),
		dialLast:   now,
		udpRate:    float64(maxInt(maxUDPPPS, 1)),
		udpTokens:  float64(maxInt(maxUDPPPS, 1)),
		udpLast:    now,
	}
	l.maxActive.Store(int64(maxInt(maxActive, 1)))
	return l
}

func (l *NodeLimiter) UpdateLimits(maxActive, maxDialPerSec, maxUDPPPS int) {
	l.maxActive.Store(int64(maxInt(maxActive, 1)))
	l.dialMu.Lock()
	l.dialRate = float64(maxInt(maxDialPerSec, 1))
	l.dialMu.Unlock()
	l.udpMu.Lock()
	l.udpRate = float64(maxInt(maxUDPPPS, 1))
	l.udpMu.Unlock()
}

func (l *NodeLimiter) TryAcquireConn() bool {
	// Token bucket check for dial rate
	l.dialMu.Lock()
	now := time.Now()
	elapsed := now.Sub(l.dialLast).Seconds()
	l.dialLast = now
	l.dialTokens += elapsed * l.dialRate
	if l.dialTokens > l.dialRate*2 {
		l.dialTokens = l.dialRate * 2
	}
	if l.dialTokens < 1 {
		l.dialMu.Unlock()
		return false
	}
	l.dialTokens -= 1
	l.dialMu.Unlock()

	// Active concurrency ceiling
	cur := l.activeConns.Add(1)
	if cur > l.maxActive.Load() {
		l.activeConns.Add(-1)
		return false
	}
	return true
}

func (l *NodeLimiter) ReleaseConn() {
	if l.activeConns.Add(-1) < 0 {
		l.activeConns.Store(0)
	}
}

func (l *NodeLimiter) AllowUDPPacket() bool {
	l.udpMu.Lock()
	defer l.udpMu.Unlock()
	now := time.Now()
	elapsed := now.Sub(l.udpLast).Seconds()
	l.udpLast = now
	l.udpTokens += elapsed * l.udpRate
	if l.udpTokens > l.udpRate*2 {
		l.udpTokens = l.udpRate * 2
	}
	if l.udpTokens < 1 {
		return false
	}
	l.udpTokens -= 1
	return true
}

func (l *NodeLimiter) ActiveConns() int64 {
	return l.activeConns.Load()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
