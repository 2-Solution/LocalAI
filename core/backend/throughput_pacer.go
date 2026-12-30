// SPDX-License-Identifier: MIT

package backend

import (
	"sync"
	"time"
)

// Throughput pacer settings (aipc#855): the process-wide backend ceiling
// reacts to the measured generation rate instead of sitting at a static
// number. The rate collapses when too many requests run at once (they all
// time-share the GPU and each slows down); the pacer halves the ceiling
// until the machine recovers, then steps it back up. A static ceiling (a
// fixed max_concurrent on every model) cannot do this: it is either too low
// for a healthy machine or too high for a collapsed one.
type ThroughputPacerSettings struct {
	// Enabled turns the pacer on. Off (the default), admission keeps the
	// configured static ceiling.
	Enabled bool
	// StartSlots is the ceiling the pacer begins with (and returns to after
	// a full recovery). It is the ceiling the static admission had.
	StartSlots int
	// MinSlots is the floor the pacer never goes below.
	MinSlots int
	// CalibrationTokS is the tokens/s the machine serves at StartSlots when
	// healthy. rate_threshold_pct of it, sustained, collapses the ceiling;
	// recover_pct of it, sustained, steps it back up.
	CalibrationTokS  float64
	RateThresholdPct float64
	RecoverPct       float64
	// ThresholdSustain / RecoverSustain are the hold times a rate must keep
	// its side of the band before the ceiling moves (hysteresis).
	ThresholdSustain time.Duration
	RecoverSustain   time.Duration
}

// DefaultThroughputPacerSettings is the pacer configuration used when the
// settings do not say otherwise (aipc#855 bands for the AIPC machine:
// healthy band 200-350 tok/s at two waves, collapse near 15).
func DefaultThroughputPacerSettings(startSlots int) ThroughputPacerSettings {
	return ThroughputPacerSettings{
		StartSlots:       max(startSlots, 1),
		MinSlots:         1,
		CalibrationTokS:  200,
		RateThresholdPct: 40, // collapse below 80 tok/s
		RecoverPct:       60, // step up above 120 tok/s
		ThresholdSustain: 30 * time.Second,
		RecoverSustain:   60 * time.Second,
	}
}

// PacerState is one of the stable states of the pacer.
type PacerState string

const (
	// PacerOff: the pacer does not run, admission uses the static ceiling.
	PacerOff PacerState = "off"
	// PacerHealthy: the rate is above the recovery line, the ceiling is
	// at its start value.
	PacerHealthy PacerState = "healthy"
	// PacerCollapsed: the rate stayed below the collapse line; the ceiling
	// was halved (or is at the floor).
	PacerCollapsed PacerState = "collapsed"
	// PacerRecovering: the rate is above the collapse line; the ceiling
	// steps up while the rate stays above the recovery line.
	PacerRecovering PacerState = "recovering"
)

// pacerRate feeds the pacer one rate reading. *float64 nil means "the
// machine is not generating" - not a zero rate, no move happens on it.
type ThroughputPacerRate func() *float64

// throughputPacer decides the process-wide backend ceiling from the measured
// generation rate. Pure decision logic: every clock reading arrives as an
// argument, so the halve/step-up/hysteresis rules are testable without a
// running server. The admission gate (global_admission.go) owns the slots
// themselves.
type ThroughputPacer struct {
	mu    sync.Mutex
	cfg   ThroughputPacerSettings
	rate  ThroughputPacerRate
	state PacerState
	slots int

	collapseAt float64
	recoverAt  float64
	// belowSince / aboveSince: when the rate has been under the collapse
	// line / over the recovery line since (0 = not yet).
	belowSince time.Time
	aboveSince time.Time
	// lastMove keeps a move from repeating inside the sustain window.
	lastMove time.Time
}

func NewThroughputPacer(cfg ThroughputPacerSettings, rate ThroughputPacerRate) *ThroughputPacer {
	return &ThroughputPacer{
		cfg:        cfg,
		rate:       rate,
		state:      PacerOff,
		slots:      cfg.StartSlots,
		collapseAt: cfg.CalibrationTokS * cfg.RateThresholdPct / 100,
		recoverAt:  cfg.CalibrationTokS * cfg.RecoverPct / 100,
	}
}

// Observe reads the current rate and moves the ceiling as the rules ask.
// It returns the slots now admitted. now is the wall clock of the caller
// (a test passes a fake clock).
func (p *ThroughputPacer) Observe(now time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.cfg.Enabled {
		p.state = PacerOff
		return p.cfg.StartSlots
	}

	v := p.rate()
	if v == nil {
		// Nothing is generating: the last band reading is stale, the
		// pacer holds its state (a quiet machine is not a collapsed one).
		return p.slots
	}
	rate := *v

	switch {
	case rate < p.collapseAt:
		p.aboveSince = time.Time{}
		if p.belowSince.IsZero() {
			p.belowSince = now
			return p.slots
		}
		if now.Sub(p.belowSince) >= p.cfg.ThresholdSustain && !now.Before(p.lastMove.Add(p.cfg.ThresholdSustain)) {
			if p.slots > p.cfg.MinSlots {
				p.slots = max(p.slots/2, p.cfg.MinSlots)
				p.lastMove = now
			}
			p.state = PacerCollapsed
		}
	case rate > p.recoverAt:
		p.belowSince = time.Time{}
		if p.state == PacerOff {
			p.state = PacerHealthy
			return p.slots
		}
		if p.slots >= p.cfg.StartSlots {
			p.state = PacerHealthy
			return p.slots
		}
		if p.aboveSince.IsZero() {
			p.aboveSince = now
			return p.slots
		}
		if now.Sub(p.aboveSince) >= p.cfg.RecoverSustain && !now.Before(p.lastMove.Add(p.cfg.RecoverSustain)) {
			p.slots = min(p.slots*2, p.cfg.StartSlots)
			p.lastMove = now
			if p.slots >= p.cfg.StartSlots {
				p.state = PacerHealthy
			} else {
				p.state = PacerRecovering
			}
		}
	default:
		// Inside the band (collapse line .. recovery line): hysteresis -
		// nothing moves, the current state holds.
		p.belowSince = time.Time{}
		p.aboveSince = time.Time{}
		if p.state == PacerOff {
			p.state = PacerHealthy
		}
	}
	return p.slots
}

// Status is the pacer's view for the status endpoint.
type PacerStatus struct {
	Enabled         bool       `json:"enabled"`
	State           PacerState `json:"state"`
	Slots           int        `json:"slots"`
	MinSlots        int        `json:"min_slots"`
	StartSlots      int        `json:"start_slots"`
	Rate            *float64   `json:"tokens_per_second"`
	CollapseRate    float64    `json:"collapse_rate_tok_s"`
	RecoveryRate    float64    `json:"recovery_rate_tok_s"`
	CalibrationRate float64    `json:"calibration_tok_s"`
}

// Status reports the pacer state; it never moves the ceiling.
func (p *ThroughputPacer) Status() PacerStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return PacerStatus{
		Enabled:         p.cfg.Enabled,
		State:           p.state,
		Slots:           p.slots,
		MinSlots:        p.cfg.MinSlots,
		StartSlots:      p.cfg.StartSlots,
		Rate:            p.rate(),
		CollapseRate:    p.collapseAt,
		RecoveryRate:    p.recoverAt,
		CalibrationRate: p.cfg.CalibrationTokS,
	}
}

// PaceBackendAdmission wires the pacer into the process-wide admission.
// rate reads the measured generation rate of this machine (nil while it is
// not generating). It is called once at startup and again on every settings
// change; a second call replaces the settings and the rate source.
func PaceBackendAdmission(cfg ThroughputPacerSettings, rate ThroughputPacerRate) {
	base := GlobalBackendLimit()
	p := NewThroughputPacer(cfg, rate)
	p.slots = min(cfg.StartSlots, base)
	backendAdmission.Lock()
	backendAdmission.limit = p.slots
	backendAdmission.slots = make(chan struct{}, max(p.slots, 1))
	backendAdmission.pacer = p
	backendAdmission.Unlock()
}

// PaceStatus is the pacer's status for the admin endpoint; with no pacer
// configured it reports the static ceiling and state "off".
func PaceStatus() PacerStatus {
	backendAdmission.RLock()
	p, limit := backendAdmission.pacer, backendAdmission.limit
	backendAdmission.RUnlock()
	if p == nil {
		return PacerStatus{
			Enabled:    false,
			State:      PacerOff,
			Slots:      limit,
			StartSlots: limit,
		}
	}
	return p.Status()
}

// PaceObserve reads the measured rate and moves the ceiling as the rules
// ask. It is driven by the admission observer loop; without a pacer it is a
// no-op. The returned slots are the ceiling after this observation.
func PaceObserve(now time.Time) int {
	backendAdmission.RLock()
	p := backendAdmission.pacer
	backendAdmission.RUnlock()
	if p == nil {
		return 0
	}
	slots := p.Observe(now)
	backendAdmission.Lock()
	if backendAdmission.pacer == p && slots != backendAdmission.limit {
		backendAdmission.limit = slots
		backendAdmission.slots = make(chan struct{}, max(slots, 1))
	}
	backendAdmission.Unlock()
	return slots
}
