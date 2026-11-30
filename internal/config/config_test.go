package config

import "testing"

func TestSQLiteIsTheDefault(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.DB.Postgres() {
		t.Fatal("no Postgres host set, but Postgres chosen")
	}
}

func TestArrStylePostgresSettings(t *testing.T) {
	t.Setenv("LLIBRO__POSTGRES__HOST", "10.0.0.5")
	t.Setenv("LLIBRO__POSTGRES__PORT", "5433")
	t.Setenv("LLIBRO__POSTGRES__USER", "u")
	t.Setenv("LLIBRO__POSTGRES__PASSWORD", "p")
	t.Setenv("LLIBRO__POSTGRES__MAINDB", "llibro-main")
	t.Setenv("DB_HOST", "ignored")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := DB{Host: "10.0.0.5", Port: 5433, User: "u", Pass: "p", Name: "llibro-main", SSLMode: "disable"}
	if c.DB != want {
		t.Fatalf("got %+v, want %+v", c.DB, want)
	}
}

func TestShortPostgresSettings(t *testing.T) {
	t.Setenv("DB_HOST", "pg")
	t.Setenv("DB_NAME", "llibro-main")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !c.DB.Postgres() || c.DB.Host != "pg" || c.DB.Name != "llibro-main" {
		t.Fatalf("got %+v", c.DB)
	}
}
