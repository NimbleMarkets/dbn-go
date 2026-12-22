// Copyright (c) 2026 Neomantra Corp

package dbn_live_server

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("server config and playback clock", func() {
	const firstTs = uint64(1609160400006001487) // 2020-12-28T13:00:00.006001487Z
	var (
		fixedNow   = time.Date(2026, 10, 26, 14, 30, 0, 0, time.UTC)
		wallOrigin = time.Date(2026, 10, 26, 14, 30, 5, 0, time.UTC)
		day1       = time.Date(2020, 12, 28, 0, 0, 0, 0, time.UTC)
		lastTs     = uint64(time.Date(2020, 12, 28, 20, 0, 0, 0, time.UTC).UnixNano())
	)
	cfgWith := func(mod func(*ServerConfig)) ServerConfig {
		cfg := ServerConfig{Rate: 1, Now: func() time.Time { return fixedNow }}
		if mod != nil {
			mod(&cfg)
		}
		return cfg
	}

	It("parses defaults, whitespace and date-only timestamps", func() {
		s, err := ParseStartSpec("  now ")
		Expect(err).ToNot(HaveOccurred())
		Expect(s.Kind).To(Equal(StartNow))
		s, err = ParseStartSpec("2020-12-28")
		Expect(err).ToNot(HaveOccurred())
		Expect(s.Kind).To(Equal(StartAt))
		Expect(s.At.Equal(time.Date(2020, 12, 28, 0, 0, 0, 0, time.UTC))).To(BeTrue())

		r, err := ParseRemapSpec("")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.Kind).To(Equal(RemapNone))
		r, err = ParseRemapSpec(" today ")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.Kind).To(Equal(RemapToday))

		c, err := ParseClockMode("")
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(Equal(ClockShared))
		c, err = ParseClockMode(" session ")
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(Equal(ClockSession))

		for in, want := range map[string]AtEnd{"": AtEndHold, "hold": AtEndHold, " loop ": AtEndLoop, "close": AtEndClose} {
			a, err := ParseAtEnd(in)
			Expect(err).ToNot(HaveOccurred())
			Expect(a).To(Equal(want), "input %q", in)
		}
	})

	It("treats a timeline that ends before it starts as a single instant", func() {
		c := newPlaybackClock(cfgWith(func(cfg *ServerConfig) {
			cfg.Start = StartSpec{Kind: StartAt, At: fixedNow} // clamps to the end of the data
		}), firstTs, firstTs-1, wallOrigin)
		Expect(c.startRec).To(Equal(firstTs))
	})

	It("parses flag values", func() {
		s, err := ParseStartSpec("")
		Expect(err).ToNot(HaveOccurred())
		Expect(s.Kind).To(Equal(StartFirst))
		s, err = ParseStartSpec("now")
		Expect(err).ToNot(HaveOccurred())
		Expect(s.Kind).To(Equal(StartNow))
		s, err = ParseStartSpec("2020-12-28T14:00:00Z")
		Expect(err).ToNot(HaveOccurred())
		Expect(s.Kind).To(Equal(StartAt))
		Expect(s.At.Equal(time.Date(2020, 12, 28, 14, 0, 0, 0, time.UTC))).To(BeTrue())
		_, err = ParseStartSpec("bogus")
		Expect(err).To(HaveOccurred())

		r, err := ParseRemapSpec("none")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.Kind).To(Equal(RemapNone))
		r, err = ParseRemapSpec("today")
		Expect(err).ToNot(HaveOccurred())
		Expect(r.Kind).To(Equal(RemapToday))
		r, err = ParseRemapSpec("-72h")
		Expect(err).ToNot(HaveOccurred())
		Expect(r).To(Equal(RemapSpec{Kind: RemapOffset, Offset: -72 * time.Hour}))
		_, err = ParseRemapSpec("bogus")
		Expect(err).To(HaveOccurred())

		c, err := ParseClockMode("shared")
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(Equal(ClockShared))
		c, err = ParseClockMode("session")
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(Equal(ClockSession))
		_, err = ParseClockMode("bogus")
		Expect(err).To(HaveOccurred())

		for in, want := range map[string]AtEnd{"hold": AtEndHold, "loop": AtEndLoop, "close": AtEndClose} {
			a, err := ParseAtEnd(in)
			Expect(err).ToNot(HaveOccurred())
			Expect(a).To(Equal(want))
		}
		_, err = ParseAtEnd("bogus")
		Expect(err).To(HaveOccurred())
	})

	It("fills in config defaults", func() {
		cfg := ServerConfig{}.withDefaults()
		Expect(cfg.SlowReaderLag).To(Equal(5 * time.Second))
		Expect(cfg.Now).ToNot(BeNil())
		Expect(cfg.Logger).ToNot(BeNil())
		Expect(cfg.LsgVersion).To(HavePrefix("dbn-go-"))
		Expect(cfg.Rate).To(BeZero())
	})

	It("remap today offsets the first day to today", func() {
		c := newPlaybackClock(cfgWith(func(c *ServerConfig) { c.Remap = RemapSpec{Kind: RemapToday} }), firstTs, lastTs, wallOrigin)
		today := time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
		Expect(c.wireOffset(0)).To(Equal(int64(today.Sub(day1))))
	})

	It("start now picks the same time of day on the first day", func() {
		c := newPlaybackClock(cfgWith(func(c *ServerConfig) { c.Start = StartSpec{Kind: StartNow} }), firstTs, lastTs, wallOrigin)
		Expect(c.startRec).To(Equal(uint64(time.Date(2020, 12, 28, 14, 30, 0, 0, time.UTC).UnixNano())))
	})

	It("start now is not clamped past the end of the data", func() {
		early := uint64(time.Date(2020, 12, 28, 14, 0, 0, 0, time.UTC).UnixNano())
		c := newPlaybackClock(cfgWith(func(c *ServerConfig) { c.Start = StartSpec{Kind: StartNow} }), firstTs, early, wallOrigin)
		Expect(c.startRec).To(BeNumerically(">", early))
	})

	It("start at clamps to the timeline", func() {
		before := cfgWith(func(c *ServerConfig) { c.Start = StartSpec{Kind: StartAt, At: day1} })
		Expect(newPlaybackClock(before, firstTs, lastTs, wallOrigin).startRec).To(Equal(firstTs))
		after := cfgWith(func(c *ServerConfig) { c.Start = StartSpec{Kind: StartAt, At: day1.Add(48 * time.Hour)} })
		Expect(newPlaybackClock(after, firstTs, lastTs, wallOrigin).startRec).To(Equal(lastTs))
		mid := time.Date(2020, 12, 28, 15, 0, 0, 0, time.UTC)
		within := cfgWith(func(c *ServerConfig) { c.Start = StartSpec{Kind: StartAt, At: mid} })
		Expect(newPlaybackClock(within, firstTs, lastTs, wallOrigin).startRec).To(Equal(uint64(mid.UnixNano())))
	})

	It("rate scales pacing", func() {
		c := newPlaybackClock(cfgWith(func(c *ServerConfig) { c.Rate = 10 }), firstTs, lastTs, wallOrigin)
		start := c.startRec
		Expect(c.dueWall(start)).To(Equal(wallOrigin))
		Expect(c.dueWall(start + uint64(10*time.Second))).To(Equal(wallOrigin.Add(time.Second)))
		// records before the start are already due
		Expect(c.dueWall(start - uint64(10*time.Second)).Before(wallOrigin)).To(BeTrue())
	})

	It("wireNow inverts dueWall", func() {
		clk := wallOrigin
		c := newPlaybackClock(cfgWith(func(c *ServerConfig) {
			c.Rate = 10
			c.Remap = RemapSpec{Kind: RemapOffset, Offset: time.Hour}
			c.Now = func() time.Time { return clk }
		}), firstTs, lastTs, wallOrigin)
		Expect(c.wireNow()).To(Equal(c.startRec + uint64(time.Hour)))
		clk = wallOrigin.Add(2 * time.Second)
		Expect(c.wireNow()).To(Equal(c.startRec + uint64(time.Hour) + uint64(20*time.Second)))
		Expect(c.dueWall(c.wireNow())).To(Equal(clk))
	})

	It("rate 0 never waits", func() {
		c := newPlaybackClock(cfgWith(func(c *ServerConfig) { c.Rate = 0 }), firstTs, lastTs, wallOrigin)
		Expect(c.dueWall(firstTs)).To(Equal(wallOrigin))
		Expect(c.dueWall(lastTs + uint64(100*time.Hour))).To(Equal(wallOrigin))
		Expect(c.dueWall(0)).To(Equal(wallOrigin))
	})

	It("rate 0 wireNow is the start wire timestamp", func() {
		c := newPlaybackClock(cfgWith(func(c *ServerConfig) {
			c.Rate = 0
			c.Remap = RemapSpec{Kind: RemapOffset, Offset: -72 * time.Hour}
		}), firstTs, lastTs, wallOrigin)
		Expect(c.wireNow()).To(Equal(firstTs - uint64(72*time.Hour)))
	})

	It("loop advances by whole days", func() {
		c := newPlaybackClock(cfgWith(nil), firstTs, lastTs, wallOrigin)
		Expect(c.lapLen()).To(Equal(24 * time.Hour))
		Expect(c.wireOffset(2) - c.wireOffset(0)).To(Equal(int64(48 * time.Hour)))

		multi := uint64(time.Date(2020, 12, 30, 1, 0, 0, 0, time.UTC).UnixNano())
		c = newPlaybackClock(cfgWith(nil), firstTs, multi, wallOrigin)
		Expect(c.lapLen()).To(Equal(72 * time.Hour))

		// degenerate: lastTs exactly at midnight still advances a day
		c = newPlaybackClock(cfgWith(nil), uint64(day1.UnixNano()), uint64(day1.UnixNano()), wallOrigin)
		Expect(c.lapLen()).To(Equal(24 * time.Hour))
	})

	It("saturates wireNow without wrapping at high rates and long uptimes", func() {
		clk := wallOrigin.Add(48 * time.Hour)
		c := newPlaybackClock(cfgWith(func(c *ServerConfig) {
			c.Rate = 100000
			c.AtEnd = AtEndLoop
			c.Now = func() time.Time { return clk }
		}), firstTs, lastTs, wallOrigin)
		now := c.wireNow()
		Expect(now).To(BeNumerically(">", firstTs))
		Expect(int64(now)).To(BeNumerically(">", 0))
		Expect(c.lapAt(now)).To(BeNumerically(">", 0))
	})
})
