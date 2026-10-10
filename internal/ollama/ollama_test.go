package ollama

import "testing"

func TestHostReadsOllamaHostLikeTheCLI(t *testing.T) {
	for in, want := range map[string]string{
		"":                        DefaultHost,
		"0.0.0.0":                 "http://127.0.0.1:11434",
		"localhost:8080":          "http://localhost:8080",
		"https://gpu.lan":         "https://gpu.lan:11434",
		"http://127.0.0.1:11434/": "http://127.0.0.1:11434",
		"[::1]:9000":              "http://[::1]:9000",
	} {
		t.Setenv("OLLAMA_HOST", in)
		if got := Host(); got != want {
			t.Errorf("OLLAMA_HOST=%q: %q, want %q", in, got, want)
		}
	}
}
