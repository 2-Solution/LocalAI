package config_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/config"
)

// Active throughput pacing (aipc#855): the pacer switch and bands are
// runtime settings, persisted through runtime_settings.json like every
// other field of the registry.
var _ = Describe("inference pacing runtime settings", func() {
	It("is off by default and the snapshot carries the defaults", func() {
		o := config.NewApplicationConfig()
		st := o.ToRuntimeSettings()

		Expect(*st.InferencePacingEnabled).To(BeFalse())
		Expect(*st.InferencePacingCalibrationTokS).To(Equal(200.0))
		Expect(*st.InferencePacingRateThresholdPct).To(Equal(40.0))
		Expect(*st.InferencePacingRecoverPct).To(Equal(60.0))
		Expect(*st.InferencePacingMinSlots).To(Equal(1))
	})

	It("applies a posted settings body to the config", func() {
		o := config.NewApplicationConfig()
		on := true
		cal := 300.0
		thr := 25.0
		rec := 50.0
		minSlots := 2
		o.ApplyRuntimeSettings(&config.RuntimeSettings{
			InferencePacingEnabled:          &on,
			InferencePacingCalibrationTokS:  &cal,
			InferencePacingRateThresholdPct: &thr,
			InferencePacingRecoverPct:       &rec,
			InferencePacingMinSlots:         &minSlots,
		})

		Expect(o.InferencePacingEnabled).To(BeTrue())
		Expect(o.InferencePacingCalibrationTokS).To(Equal(300.0))
		Expect(o.InferencePacingRateThresholdPct).To(Equal(25.0))
		Expect(o.InferencePacingRecoverPct).To(Equal(50.0))
		Expect(o.InferencePacingMinSlots).To(Equal(2))
	})

	It("leaves the values alone when the settings do not mention them", func() {
		o := config.NewApplicationConfig()
		on := true
		o.ApplyRuntimeSettings(&config.RuntimeSettings{InferencePacingEnabled: &on})
		o.ApplyRuntimeSettings(&config.RuntimeSettings{})

		Expect(o.InferencePacingEnabled).To(BeTrue())
		Expect(o.InferencePacingCalibrationTokS).To(Equal(200.0))
	})

	It("takes a persisted value at startup over the default", func() {
		o := config.NewApplicationConfig()
		on := true
		minSlots := 3
		o.ApplyRuntimeSettingsAtStartup(&config.RuntimeSettings{
			InferencePacingEnabled:  &on,
			InferencePacingMinSlots: &minSlots,
		})

		Expect(o.InferencePacingEnabled).To(BeTrue())
		Expect(o.InferencePacingMinSlots).To(Equal(3))
	})
})
