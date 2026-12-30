package application

import (
	"time"

	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	"github.com/mudler/xlog"
)

// paceObserveInterval is how often the pacer reads the measured rate. The
// telemetry window is 10s (hosttelemetry.ThroughputWindow), so 5s keeps the
// band readings fresh without chasing every request.
const paceObserveInterval = 5 * time.Second

// wireThroughputPacer builds the pacer settings from the config and hands
// them to the process-wide admission. The rate is this machine's total
// generation rate from the telemetry hub (nil while it generates nothing).
// It runs at startup (after the persisted settings are merged) and after
// every live settings change, so the switch and bands apply without restart.
func (a *Application) wireThroughputPacer() {
	cfg := a.ApplicationConfig()
	settings := backend.DefaultThroughputPacerSettings(cfg.MaxConcurrentBackendRequests)
	settings.Enabled = cfg.InferencePacingEnabled
	settings.StartSlots = max(cfg.MaxConcurrentBackendRequests, 1)
	settings.MinSlots = max(cfg.InferencePacingMinSlots, 1)
	if settings.MinSlots > settings.StartSlots {
		settings.MinSlots = settings.StartSlots
	}
	if cfg.InferencePacingCalibrationTokS > 0 {
		settings.CalibrationTokS = cfg.InferencePacingCalibrationTokS
	}
	if cfg.InferencePacingRateThresholdPct > 0 {
		settings.RateThresholdPct = cfg.InferencePacingRateThresholdPct
	}
	if cfg.InferencePacingRecoverPct > 0 {
		settings.RecoverPct = cfg.InferencePacingRecoverPct
	}
	backend.PaceBackendAdmission(settings, func() *float64 {
		t := hosttelemetry.Local().Telemetry(hosttelemetry.LocalID)
		if t == nil {
			return nil
		}
		return t.TokensPerSecond
	})
	if settings.Enabled {
		xlog.Info("Active throughput pacing enabled",
			"start_slots", settings.StartSlots,
			"min_slots", settings.MinSlots,
			"calibration_tok_s", settings.CalibrationTokS,
			"collapse_below_tok_s", settings.CalibrationTokS*settings.RateThresholdPct/100,
			"recover_above_tok_s", settings.CalibrationTokS*settings.RecoverPct/100)
	}
}

// startThroughputPacerLoop reads the measured rate on a timer and moves the
// admission ceiling with it. One goroutine for the process; it lives until
// the process exits (the admission state is process state too).
func (a *Application) startThroughputPacerLoop() {
	go func() {
		ticker := time.NewTicker(paceObserveInterval)
		defer ticker.Stop()
		for range ticker.C {
			backend.PaceObserve(time.Now())
		}
	}()
}

// paceRelevant reports whether a settings change touches the pacer. The
// static ceiling itself (MaxConcurrentBackendRequests) is env-only, not a
// runtime setting, so only the pacer fields can change at runtime.
func paceRelevant(s config.RuntimeSettings) bool {
	return s.InferencePacingEnabled != nil ||
		s.InferencePacingCalibrationTokS != nil ||
		s.InferencePacingRateThresholdPct != nil ||
		s.InferencePacingRecoverPct != nil ||
		s.InferencePacingMinSlots != nil
}
