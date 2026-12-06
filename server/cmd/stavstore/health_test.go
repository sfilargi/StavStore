package main

import "testing"

func TestHealthURL(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.15:8060": "http://192.168.1.15:8060/healthz",
		":8080":             "http://127.0.0.1:8080/healthz",
		"0.0.0.0:8060":      "http://127.0.0.1:8060/healthz",
		"[::]:8060":         "http://127.0.0.1:8060/healthz",
		"[::1]:8060":        "http://[::1]:8060/healthz",
		"localhost:9000":    "http://localhost:9000/healthz",
	} {
		got, err := healthURL(in)
		if err != nil || got != want {
			t.Errorf("healthURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := healthURL("8060"); err == nil {
		t.Error("healthURL(\"8060\"): want error")
	}
}
