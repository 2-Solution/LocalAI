// SPDX-License-Identifier: MIT

package backend_test

import (
	"time"

	"github.com/mudler/LocalAI/core/backend"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fixedRate feeds the pacer one rate reading for every observation.
func fixedRate(v *float64) backend.ThroughputPacerRate {
	return func() *float64 { return v }
}

var _ = Describe("throughput pacer", func() {
	var (
		t0    time.Time
		rate  *float64
		setRate func(v *float64)
		pacer *backend.ThroughputPacer
		cfg   backend.ThroughputPacerSettings
	)

	BeforeEach(func() {
		t0 = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
		setRate = func(v *float64) { rate = v }
		setRate(nil)
		cfg = backend.ThroughputPacerSettings{
			Enabled:           true,
			StartSlots:        8,
			MinSlots:          2,
			CalibrationTokS:   200,
			RateThresholdPct:  40, // collapse below 80 tok/s
			RecoverPct:        60, // step up above 120 tok/s
			ThresholdSustain:  30 * time.Second,
			RecoverSustain:    60 * time.Second,
		}
		pacer = backend.NewThroughputPacer(cfg, func() *float64 { return rate })
	})

	It("stays at the start slots while disabled", func() {
		cfg.Enabled = false
		pacer = backend.NewThroughputPacer(cfg, func() *float64 { return rate })
		setRate(ptr(5.0))
		Expect(pacer.Observe(t0)).To(Equal(8))
		Expect(pacer.Status().State).To(Equal(backend.PacerOff))
	})

	It("holds the ceiling while nothing is generating", func() {
		setRate(nil)
		Expect(pacer.Observe(t0.Add(time.Minute))).To(Equal(8))
		Expect(pacer.Status().State).To(Equal(backend.PacerOff))
	})

	It("collapses only after the rate stayed below the threshold", func() {
		setRate(ptr(15.0)) // deep collapse
		Expect(pacer.Observe(t0)).To(Equal(8)) // first sighting: start the band
		Expect(pacer.Observe(t0.Add(29 * time.Second))).To(Equal(8))
		Expect(pacer.Observe(t0.Add(31 * time.Second))).To(Equal(4)) // halved
		Expect(pacer.Status().State).To(Equal(backend.PacerCollapsed))
	})

	It("halves again per sustain window, never below the floor", func() {
		setRate(ptr(15.0))
		Expect(pacer.Observe(t0)).To(Equal(8))
		Expect(pacer.Observe(t0.Add(31 * time.Second))).To(Equal(4))
		Expect(pacer.Observe(t0.Add(62 * time.Second))).To(Equal(2))
		Expect(pacer.Observe(t0.Add(93 * time.Second))).To(Equal(2)) // floor
		Expect(pacer.Status().Slots).To(Equal(2))
	})

	It("does not collapse on a single low reading", func() {
		setRate(ptr(15.0))
		Expect(pacer.Observe(t0)).To(Equal(8))
		setRate(ptr(300.0)) // recovered again before the sustain elapsed
		Expect(pacer.Observe(t0.Add(10 * time.Second))).To(Equal(8))
		Expect(pacer.Observe(t0.Add(20 * time.Second))).To(Equal(8))
	})

	It("steps up only after the rate stayed above the recovery line", func() {
		setRate(ptr(15.0))
		Expect(pacer.Observe(t0)).To(Equal(8))
		Expect(pacer.Observe(t0.Add(31 * time.Second))).To(Equal(4))
		setRate(ptr(250.0))
		Expect(pacer.Observe(t0.Add(60 * time.Second))).To(Equal(4)) // band start
		Expect(pacer.Observe(t0.Add(119 * time.Second))).To(Equal(4))
		Expect(pacer.Observe(t0.Add(121 * time.Second))).To(Equal(8)) // doubled, capped
		Expect(pacer.Status().State).To(Equal(backend.PacerHealthy))
	})

	It("hysteresis: a rate inside the band moves nothing", func() {
		setRate(ptr(100.0)) // between 80 and 120
		Expect(pacer.Observe(t0.Add(time.Minute))).To(Equal(8))
		Expect(pacer.Observe(t0.Add(2 * time.Minute))).To(Equal(8))
		Expect(pacer.Status().State).To(Equal(backend.PacerHealthy))
	})

	It("reports the bands and the live rate in the status", func() {
		setRate(ptr(91.5))
		st := pacer.Status()
		Expect(st.Enabled).To(BeTrue())
		Expect(st.CollapseRate).To(Equal(80.0))
		Expect(st.RecoveryRate).To(Equal(120.0))
		Expect(st.Rate).NotTo(BeNil())
		Expect(*st.Rate).To(Equal(91.5))
	})
})

func ptr(v float64) *float64 { return &v }