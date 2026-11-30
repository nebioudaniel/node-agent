package main

import "testing"

func TestEnvDefault(t *testing.T) {
	const key = "TC_TEST_ENV_DEFAULT"

	t.Run("set uses env value", func(t *testing.T) {
		t.Setenv(key, "from-env")
		if got := envDefault(key, "fallback"); got != "from-env" {
			t.Fatalf("envDefault = %q, want %q", got, "from-env")
		}
	})

	t.Run("unset uses fallback", func(t *testing.T) {
		t.Setenv(key, "")
		if got := envDefault(key, "fallback"); got != "fallback" {
			t.Fatalf("envDefault = %q, want %q", got, "fallback")
		}
	})
}
