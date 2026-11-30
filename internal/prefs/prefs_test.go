package prefs

import (
	"context"
	"strings"
	"testing"

	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

// base is a complete, valid set of settings.
func base(t *testing.T) Prefs {
	return Prefs{LogLevel: "info", MediaDir: t.TempDir(), AudibleRegion: "us", ScanHours: 6, TrashDays: 14,
		StallMinutes: 60, RetryHours: 6, MaxAttempts: 3, WorkDir: t.TempDir(), MaxKbps: 128}
}

func with(p Prefs, f func(*Prefs)) Prefs { f(&p); return p }

func TestDefaultsSaveAndReload(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			box := secret.New(make([]byte, 32))
			def := base(t)
			l, err := Load(ctx, db, box, def)
			if err != nil || l.Get() != def || l.ABS() != nil {
				t.Fatalf("defaults: %+v %v", l.Get(), err)
			}
			var seen Prefs
			l.OnChange(func(p Prefs) { seen = p })

			other := t.TempDir()
			if _, err := l.Save(ctx, with(def, func(p *Prefs) {
				p.MediaDir, p.AudibleRegion, p.ABSURL, p.ABSAPIKey, p.StallMinutes = other, "UK", "http://abs:13378/", "abs-secret-key", 30
				p.PublicURL, p.LogLevel, p.KeepSeeding, p.MaxKbps = "https://books.example.com/", "DEBUG", true, 96
			}), false); err != nil {
				t.Fatal(err)
			}
			if seen.AudibleRegion != "uk" || seen.ABSURL != "http://abs:13378" || l.ABS() == nil ||
				seen.PublicURL != "https://books.example.com" || seen.LogLevel != "debug" {
				t.Fatalf("after save: %+v", seen)
			}
			var raw string
			db.QueryRow(ctx, "SELECT value FROM settings WHERE key = 'prefs'").Scan(&raw)
			if strings.Contains(raw, "abs-secret-key") {
				t.Fatal("ABS key stored in plain text")
			}
			// Reload: saved values win over the environment defaults.
			l2, err := Load(ctx, db, box, def)
			if err != nil || l2.Get().MediaDir != other || l2.Get().ABSAPIKey != "abs-secret-key" || l2.Get().StallMinutes != 30 ||
				!l2.Get().KeepSeeding || l2.Get().MaxKbps != 96 {
				t.Fatalf("reload: %+v %v", l2.Get(), err)
			}
			// Blank key keeps it; clearKey removes it; no URL means no ABS.
			l2.Save(ctx, with(l2.Get(), func(p *Prefs) { p.ABSAPIKey = "" }), false)
			if l2.Get().ABSAPIKey != "abs-secret-key" {
				t.Fatal("blank key didn't keep the saved one")
			}
			l2.Save(ctx, with(l2.Get(), func(p *Prefs) { p.ABSURL, p.ABSAPIKey = "", "" }), true)
			if l2.ABS() != nil || l2.Get().ABSAPIKey != "" {
				t.Fatal("ABS still connected after removing it")
			}
		})
	}
}

func TestValidate(t *testing.T) {
	ok := base(t)
	if err := Validate(&ok); err != nil {
		t.Fatalf("base rejected: %v", err)
	}
	for name, p := range map[string]Prefs{
		"relative library": with(ok, func(p *Prefs) { p.MediaDir = "relative" }),
		"missing library":  with(ok, func(p *Prefs) { p.MediaDir += "/missing" }),
		"region":           with(ok, func(p *Prefs) { p.AudibleRegion = "mars" }),
		"abs url":          with(ok, func(p *Prefs) { p.ABSURL = "abs:13378" }),
		"stall":            with(ok, func(p *Prefs) { p.StallMinutes = 1 }),
		"app url":          with(ok, func(p *Prefs) { p.PublicURL = "books.example.com" }),
		"log level":        with(ok, func(p *Prefs) { p.LogLevel = "loud" }),
		"work dir":         with(ok, func(p *Prefs) { p.WorkDir = "scratch" }),
		"scan":             with(ok, func(p *Prefs) { p.ScanHours = 0 }),
		"trash":            with(ok, func(p *Prefs) { p.TrashDays = 365 }),
		"attempts":         with(ok, func(p *Prefs) { p.MaxAttempts = 0 }),
		"bitrate":          with(ok, func(p *Prefs) { p.MaxKbps = 1000 }),
	} {
		if err := Validate(&p); err == nil {
			t.Errorf("%s: accepted %+v", name, p)
		}
	}
}

// Settings saved before a field existed get that field's default.
func TestNewFieldsDefault(t *testing.T) {
	def := base(t)
	got := merge(def, Prefs{MediaDir: "/saved", AudibleRegion: "uk", StallMinutes: 30})
	if got.MediaDir != "/saved" || got.MaxKbps != 128 || got.RetryHours != 6 || got.WorkDir != def.WorkDir || got.LogLevel != "info" {
		t.Fatalf("%+v", got)
	}
}
