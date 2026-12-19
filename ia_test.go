package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain deixa o próprio binário de teste fazer o papel de conector de IA quando ESTUDIO_FAKE_CONECTOR=1.
func TestMain(m *testing.M) {
	if os.Getenv("ESTUDIO_FAKE_CONECTOR") == "1" {
		conectorFalso()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func conectorFalso() {
	var ped map[string]any
	json.NewDecoder(os.Stdin).Decode(&ped)
	// grava o que recebeu e os argumentos para o teste conferir
	if d := os.Getenv("ESTUDIO_FAKE_LOG"); d != "" {
		b, _ := json.Marshal(map[string]any{"pedido": ped, "args": os.Args[1:]})
		os.WriteFile(d, b, 0o644)
	}
	if os.Getenv("ESTUDIO_FAKE_LENTO") == "1" {
		time.Sleep(600 * time.Millisecond)
	}
	var resp map[string]any
	switch {
	case ped["provedor"] == "claude":
		resp = map[string]any{"ok": false, "erro": "falta a chave de API do Claude: informe na tela de IA"}
	case ped["acao"] == "roteiro":
		resp = map[string]any{"ok": true, "nome": "Teste", "cenas": []any{map[string]any{"plano": "Geral", "acao": "a", "prompt": "p"}}}
	case ped["acao"] == "publicar":
		resp = map[string]any{"ok": true, "titulo": "T " + fmt.Sprint(ped["plataforma"]), "texto": "L"}
	case ped["acao"] == "melhorar":
		resp = map[string]any{"ok": true, "prompt": "melhor: " + fmt.Sprint(ped["prompt"])}
	default:
		resp = map[string]any{"ok": true, "resposta": "ok"}
	}
	json.NewEncoder(os.Stdout).Encode(resp)
}

func usaConectorFalso(t *testing.T) (logPath string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logPath = filepath.Join(t.TempDir(), "pedido.json")
	t.Setenv("ESTUDIO_CONECTOR", exe)
	t.Setenv("ESTUDIO_FAKE_CONECTOR", "1")
	t.Setenv("ESTUDIO_FAKE_LOG", logPath)
	return logPath
}

func json2(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("resposta não é JSON (%d): %s", w.Code, w.Body)
	}
	return m
}

var hJSON = map[string]string{"Content-Type": "application/json"}

func TestIAConfigNuncaDevolveAChave(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "chave-do-ambiente")
	t.Setenv("ESTUDIO_CONECTOR", "")
	s, h := novoServidor(t)
	corpo := `{"provedor":"gemini","chave":"  SEGREDO-123  ","modelo":"gemini-x","ativo":true}`
	if w := pedido(h, "PUT", "/api/ia", strings.NewReader(corpo), hJSON); w.Code != 200 {
		t.Fatalf("salvar: %d %s", w.Code, w.Body)
	}
	w := pedido(h, "GET", "/api/ia", nil, nil)
	if strings.Contains(w.Body.String(), "SEGREDO-123") || strings.Contains(w.Body.String(), "chave-do-ambiente") {
		t.Fatalf("a chave vazou: %s", w.Body)
	}
	st := json2(t, w)
	if st["ativo"] != "gemini" {
		t.Errorf("ativo = %v", st["ativo"])
	}
	g := st["provedores"].(map[string]any)["gemini"].(map[string]any)
	if g["tem_chave"] != true || g["origem"] != "arquivo" || g["modelo"] != "gemini-x" {
		t.Errorf("gemini: %v", g)
	}
	o := st["provedores"].(map[string]any)["openai"].(map[string]any)
	if o["tem_chave"] != true || o["origem"] != "ambiente" {
		t.Errorf("openai deveria usar a variável de ambiente: %v", o)
	}
	if ol := st["provedores"].(map[string]any)["ollama"].(map[string]any); ol["tem_chave"] != false || ol["exige_chave"] != false {
		t.Errorf("ollama não precisa de chave: %v", ol)
	}
	// o arquivo guarda a chave aparada e só o dono lê (em sistemas que respeitam permissões)
	b, _ := os.ReadFile(s.iaConfigPath())
	if !strings.Contains(string(b), `"chave": "SEGREDO-123"`) {
		t.Errorf("arquivo sem a chave aparada: %s", b)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(s.iaConfigPath()); fi.Mode().Perm() != 0o600 {
			t.Errorf("permissão %v", fi.Mode().Perm())
		}
	}
	// salvar de novo sem chave mantém a atual; apagar_chave remove
	pedido(h, "PUT", "/api/ia", strings.NewReader(`{"provedor":"gemini","modelo":"outro"}`), hJSON)
	b, _ = os.ReadFile(s.iaConfigPath())
	if !strings.Contains(string(b), "SEGREDO-123") || !strings.Contains(string(b), `"outro"`) {
		t.Errorf("deveria manter a chave e trocar o modelo: %s", b)
	}
	pedido(h, "PUT", "/api/ia", strings.NewReader(`{"provedor":"gemini","apagar_chave":true}`), hJSON)
	b, _ = os.ReadFile(s.iaConfigPath())
	if strings.Contains(string(b), "SEGREDO-123") {
		t.Errorf("a chave deveria ter sido apagada: %s", b)
	}
}

func TestIAConfigValidaEntrada(t *testing.T) {
	_, h := novoServidor(t)
	ruins := []string{
		`{"provedor":"xyz"}`,
		`{"provedor":"openai","base_url":"ftp://x"}`,
		`{"provedor":"openai","chave":"a\nb"}`,
		`{"provedor":"openai","modelo":"` + strings.Repeat("m", 101) + `"}`,
		`nao json`,
	}
	for _, c := range ruins {
		if w := pedido(h, "PUT", "/api/ia", strings.NewReader(c), hJSON); w.Code != 400 {
			t.Errorf("%q deveria dar 400, deu %d", c, w.Code)
		}
	}
	ok := `{"provedor":"openai","base_url":"https://api.groq.com/openai/v1","modelo":"llama"}`
	if w := pedido(h, "PUT", "/api/ia", strings.NewReader(ok), hJSON); w.Code != 200 {
		t.Errorf("endereço https deveria valer: %d %s", w.Code, w.Body)
	}
}

func TestIARoteiroPeloConector(t *testing.T) {
	log := usaConectorFalso(t)
	_, h := novoServidor(t)
	corpo := `{"provedor":"ollama","ideia":"  um anjo no deserto  ","n_cenas":4,"estilo":"Cinematic"}`
	w := pedido(h, "POST", "/api/ia/roteiro", strings.NewReader(corpo), hJSON)
	if w.Code != 200 {
		t.Fatalf("roteiro: %d %s", w.Code, w.Body)
	}
	if r := json2(t, w); r["ok"] != true || len(r["cenas"].([]any)) != 1 {
		t.Errorf("resposta: %v", r)
	}
	var visto map[string]any
	b, _ := os.ReadFile(log)
	json.Unmarshal(b, &visto)
	ped := visto["pedido"].(map[string]any)
	if ped["acao"] != "roteiro" || ped["ideia"] != "um anjo no deserto" || ped["n_cenas"] != float64(4) || ped["estilo"] != "Cinematic" {
		t.Errorf("pedido ao conector: %v", ped)
	}
	args := fmt.Sprint(visto["args"])
	if !strings.Contains(args, "--config") || !strings.Contains(args, "ia.json") {
		t.Errorf("o conector precisa receber o caminho da configuração: %v", args)
	}
	if strings.Contains(string(b), "chave") {
		t.Errorf("nenhuma chave deve passar pelo Go: %s", b)
	}
}

func TestIAMelhorarETestar(t *testing.T) {
	usaConectorFalso(t)
	_, h := novoServidor(t)
	w := pedido(h, "POST", "/api/ia/melhorar", strings.NewReader(`{"prompt":"Elijah asleep","instrucao":"mais luz"}`), hJSON)
	if r := json2(t, w); w.Code != 200 || r["prompt"] != "melhor: Elijah asleep" {
		t.Errorf("melhorar: %d %v", w.Code, r)
	}
	if w := pedido(h, "POST", "/api/ia/testar", strings.NewReader(`{"provedor":"ollama"}`), hJSON); w.Code != 200 {
		t.Errorf("testar: %d %s", w.Code, w.Body)
	}
}

func TestIAPublicar(t *testing.T) {
	log := usaConectorFalso(t)
	_, h := novoServidor(t)
	w := pedido(h, "POST", "/api/ia/publicar", strings.NewReader(`{"plataforma":"ig","ideia":"Cena 1: deserto"}`), hJSON)
	if r := json2(t, w); w.Code != 200 || r["titulo"] != "T ig" {
		t.Errorf("publicar: %d %v", w.Code, r)
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), `"plataforma":"ig"`) {
		t.Errorf("o conector deveria receber a plataforma: %s", b)
	}
	for _, c := range []string{`{"plataforma":"x","ideia":"a"}`, `{"plataforma":"yt","ideia":" "}`} {
		if w := pedido(h, "POST", "/api/ia/publicar", strings.NewReader(c), hJSON); w.Code != 400 {
			t.Errorf("%s deveria dar 400, deu %d", c, w.Code)
		}
	}
}

func TestIAErrosDoConectorChegamLegiveis(t *testing.T) {
	usaConectorFalso(t)
	_, h := novoServidor(t)
	w := pedido(h, "POST", "/api/ia/testar", strings.NewReader(`{"provedor":"claude"}`), hJSON)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "chave de API do Claude") {
		t.Errorf("erro do conector deveria chegar com a mensagem dele: %d %s", w.Code, w.Body)
	}
}

func TestIAValidaPedidos(t *testing.T) {
	usaConectorFalso(t)
	_, h := novoServidor(t)
	ruins := map[string]string{
		"/api/ia/roteiro":  `{"ideia":"  "}`,
		"/api/ia/melhorar": `{"prompt":""}`,
		"/api/ia/testar":   `{"provedor":"xyz"}`,
	}
	for rota, corpo := range ruins {
		if w := pedido(h, "POST", rota, strings.NewReader(corpo), hJSON); w.Code != 400 {
			t.Errorf("%s %s deveria dar 400, deu %d", rota, corpo, w.Code)
		}
	}
	if w := pedido(h, "POST", "/api/ia/roteiro", strings.NewReader(`{"ideia":"x","n_cenas":40}`), hJSON); w.Code != 400 {
		t.Errorf("40 cenas deveria dar 400, deu %d", w.Code)
	}
}

func TestIAConectorAusente(t *testing.T) {
	t.Setenv("ESTUDIO_CONECTOR", filepath.Join(t.TempDir(), "nao-existe"))
	t.Setenv("PATH", t.TempDir())
	if _, err := conectorPath(); err == nil {
		t.Skip("há um conector instalado perto do binário de teste")
	}
	_, h := novoServidor(t)
	w := pedido(h, "POST", "/api/ia/testar", strings.NewReader(`{"provedor":"ollama"}`), hJSON)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "cargo build") {
		t.Errorf("deveria ensinar a compilar o conector: %d %s", w.Code, w.Body)
	}
}

func TestIAUmPedidoPorVez(t *testing.T) {
	usaConectorFalso(t)
	t.Setenv("ESTUDIO_FAKE_LENTO", "1")
	_, h := novoServidor(t)
	var wg sync.WaitGroup
	codigos := make([]int, 2)
	for i := range codigos {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i == 1 {
				time.Sleep(150 * time.Millisecond)
			}
			codigos[i] = pedido(h, "POST", "/api/ia/testar", strings.NewReader(`{"provedor":"ollama"}`), hJSON).Code
		}(i)
	}
	wg.Wait()
	if codigos[0] != 200 || codigos[1] != http.StatusConflict {
		t.Errorf("o segundo pedido simultâneo deveria dar 409: %v", codigos)
	}
}

// Com o conector de verdade (se estiver compilado) e um Ollama falso: confere o contrato Go ↔ Rust inteiro.
func TestIAConectorRealContraOllamaFalso(t *testing.T) {
	nome := "conector-ia"
	if runtime.GOOS == "windows" {
		nome += ".exe"
	}
	exe := filepath.Join("conector-ia", "target", "release", nome)
	if !fileExists(exe) {
		t.Skip("conector não compilado (cargo build --release em conector-ia)")
	}
	abs, _ := filepath.Abs(exe)
	t.Setenv("ESTUDIO_CONECTOR", abs)
	t.Setenv("ESTUDIO_FAKE_CONECTOR", "")

	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			http.NotFound(w, r)
			return
		}
		cena := `{"nome":"Elias","estilo":"Cinematic","negativo":"text","titulo":"Título","legenda":"Legenda #fé",` +
			`"cenas":[{"plano":"Geral","acao":"Deserto","prompt":"Wide shot."},{"plano":"Close","acao":"Elias","prompt":"Close-up."}]}`
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"role": "assistant", "content": cena}})
	}))
	defer ollama.Close()

	s, h := novoServidor(t)
	cfg := fmt.Sprintf(`{"ativo":"ollama","provedores":{"ollama":{"base_url":%q,"modelo":"m"}}}`, ollama.URL)
	if err := os.WriteFile(s.iaConfigPath(), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	w := pedido(h, "POST", "/api/ia/roteiro", strings.NewReader(`{"ideia":"Elias no deserto","n_cenas":2}`), hJSON)
	if w.Code != 200 {
		t.Fatalf("roteiro real: %d %s", w.Code, w.Body)
	}
	r := json2(t, w)
	cenas := r["cenas"].([]any)
	if len(cenas) != 2 || cenas[1].(map[string]any)["prompt"] != "Close-up." || r["titulo"] != "Título" {
		t.Errorf("resposta: %v", r)
	}
	// provedor fora do ar: mensagem útil, sem travar
	ollama.Close()
	w = pedido(h, "POST", "/api/ia/testar", strings.NewReader(`{}`), hJSON)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "Ollama") {
		t.Errorf("Ollama fora do ar: %d %s", w.Code, w.Body)
	}
	_ = exec.Command // mantém o import mesmo sem outros usos em plataformas sem o conector
}
