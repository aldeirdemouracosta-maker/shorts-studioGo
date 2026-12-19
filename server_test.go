package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

const hostTeste = "127.0.0.1:8080"

func novoServidor(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	web := fstest.MapFS{"index.html": {Data: []byte("<!DOCTYPE html><title>x</title>")}}
	s, err := newServer(t.TempDir(), hostTeste, web)
	if err != nil {
		t.Fatal(err)
	}
	return s, s.routes()
}

func pedido(h http.Handler, method, path string, body io.Reader, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+hostTeste+path, body)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestProjetoIdaEVolta(t *testing.T) {
	_, h := novoServidor(t)
	if w := pedido(h, "GET", "/api/projeto", nil, nil); w.Body.String() != "{}" {
		t.Fatalf("projeto vazio deveria ser {}, veio %q", w.Body.String())
	}
	corpo := `{"nome":"Elias","cenas":[{"plano":"x"}]}`
	if w := pedido(h, "PUT", "/api/projeto", strings.NewReader(corpo), nil); w.Code != 200 {
		t.Fatalf("PUT: %d %s", w.Code, w.Body)
	}
	if w := pedido(h, "GET", "/api/projeto", nil, nil); w.Body.String() != corpo {
		t.Fatalf("GET devolveu %q", w.Body.String())
	}
	if w := pedido(h, "PUT", "/api/projeto", strings.NewReader(`[1,2]`), nil); w.Code != 400 {
		t.Fatalf("array deveria ser recusado, veio %d", w.Code)
	}
}

func TestGuardaBloqueiaOutrosSites(t *testing.T) {
	_, h := novoServidor(t)
	if w := pedido(h, "PUT", "/api/projeto", strings.NewReader(`{}`), map[string]string{"Origin": "https://exemplo.com"}); w.Code != 403 {
		t.Fatalf("Origin externa deveria dar 403, veio %d", w.Code)
	}
	if w := pedido(h, "PUT", "/api/projeto", strings.NewReader(`{}`), map[string]string{"Sec-Fetch-Site": "cross-site"}); w.Code != 403 {
		t.Fatalf("cross-site deveria dar 403, veio %d", w.Code)
	}
	r := httptest.NewRequest("GET", "http://atacante.com:8080/api/projeto", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("Host estranho deveria dar 403, veio %d", w.Code)
	}
	if w := pedido(h, "PUT", "/api/projeto", strings.NewReader(`{}`), map[string]string{"Origin": "http://" + hostTeste}); w.Code != 200 {
		t.Fatalf("mesma origem deveria passar, veio %d", w.Code)
	}
}

func multipartClipe(t *testing.T, conteudo []byte) (io.Reader, string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	fw, _ := mw.CreateFormFile("clipe", "a.mp4")
	fw.Write(conteudo)
	mw.Close()
	return &b, mw.FormDataContentType()
}

func TestEnvioDeClipe(t *testing.T) {
	s, h := novoServidor(t)
	falso := append([]byte{0, 0, 0, 0x18}, []byte("ftypmp42....")...)

	body, ct := multipartClipe(t, falso)
	if w := pedido(h, "POST", "/api/clipes/2", body, map[string]string{"Content-Type": ct}); w.Code != 200 {
		t.Fatalf("envio válido: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(s.clipePath(2)); err != nil {
		t.Fatal("clipe não foi salvo")
	}
	body, ct = multipartClipe(t, []byte("isto é texto, não vídeo"))
	if w := pedido(h, "POST", "/api/clipes/3", body, map[string]string{"Content-Type": ct}); w.Code != 400 {
		t.Fatalf("arquivo que não é vídeo deveria dar 400, veio %d", w.Code)
	}
	body, ct = multipartClipe(t, falso)
	if w := pedido(h, "POST", "/api/clipes/0", body, map[string]string{"Content-Type": ct}); w.Code != 400 {
		t.Fatalf("cena 0 deveria dar 400, veio %d", w.Code)
	}
	if w := pedido(h, "GET", "/clipes/..%2Fprojeto.json", nil, nil); w.Code == 200 {
		t.Fatal("caminho fora da pasta de clipes não pode ser servido")
	}
	var l struct {
		Clipes []int `json:"clipes"`
	}
	json.Unmarshal(pedido(h, "GET", "/api/clipes", nil, nil).Body.Bytes(), &l)
	if len(l.Clipes) != 1 || l.Clipes[0] != 2 {
		t.Fatalf("lista de clipes = %v", l.Clipes)
	}
}

func TestPaginaInicial(t *testing.T) {
	_, h := novoServidor(t)
	if w := pedido(h, "GET", "/", nil, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "<title>") {
		t.Fatalf("página inicial: %d", w.Code)
	}
}

func TestCorpoYouTube(t *testing.T) {
	agora := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	brasilia := time.FixedZone("BRT", -3*3600)

	c, err := corpoYouTube(enviarReq{Titulo: strings.Repeat("a", 150), Texto: "oi", Quando: "2026-12-20T18:00", ConteudoIA: true}, agora, brasilia)
	if err != nil {
		t.Fatal(err)
	}
	sn := c["snippet"].(map[string]any)
	st := c["status"].(map[string]any)
	if len([]rune(sn["title"].(string))) != 100 {
		t.Error("título deveria ser cortado em 100")
	}
	if !strings.Contains(sn["description"].(string), "#shorts") {
		t.Error("deveria acrescentar #shorts")
	}
	if st["publishAt"] != "2026-12-20T21:00:00Z" {
		t.Errorf("publishAt = %v", st["publishAt"])
	}
	if st["privacyStatus"] != "private" || st["containsSyntheticMedia"] != true {
		t.Error("deveria ir privado e declarado como mídia sintética")
	}

	if _, err := corpoYouTube(enviarReq{Titulo: "x", ConteudoIA: false}, agora, brasilia); err == nil {
		t.Error("sem declaração de IA deveria falhar")
	}
	if _, err := corpoYouTube(enviarReq{Titulo: "x", ConteudoIA: true, Quando: "2026-12-10T10:00"}, agora, brasilia); err == nil {
		t.Error("data no passado deveria falhar")
	}
	if _, err := corpoYouTube(enviarReq{Titulo: " ", ConteudoIA: true}, agora, brasilia); err == nil {
		t.Error("título vazio deveria falhar")
	}
	if c, _ := corpoYouTube(enviarReq{Titulo: "x", Texto: "já tem #Shorts", ConteudoIA: true}, agora, brasilia); strings.Count(c["snippet"].(map[string]any)["description"].(string), "horts") != 1 {
		t.Error("não deveria duplicar #shorts")
	}
}

func TestEnviarVideoContraServidorFalso(t *testing.T) {
	var (
		auth     string
		metaGot  map[string]any
		recebido int
	)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST":
			auth = r.Header.Get("Authorization")
			json.NewDecoder(r.Body).Decode(&metaGot)
			w.Header().Set("Location", srv.URL+"/sessao")
		case r.Method == "PUT":
			b, _ := io.ReadAll(r.Body)
			recebido = len(b)
			fmt.Fprint(w, `{"id":"abc123"}`)
		}
	}))
	defer srv.Close()
	antigo := ytUploadURL
	ytUploadURL = srv.URL + "/upload"
	defer func() { ytUploadURL = antigo }()

	arq := filepath.Join(t.TempDir(), "v.mp4")
	os.WriteFile(arq, bytes.Repeat([]byte("x"), 5000), 0o644)
	id, err := enviarVideo(context.Background(), "tok", arq, map[string]any{"snippet": map[string]any{"title": "t"}})
	if err != nil {
		t.Fatal(err)
	}
	if id != "abc123" || auth != "Bearer tok" || recebido != 5000 || metaGot["snippet"] == nil {
		t.Fatalf("id=%q auth=%q recebido=%d meta=%v", id, auth, recebido, metaGot)
	}
}

func TestEnviarSemVideoMontado(t *testing.T) {
	_, h := novoServidor(t)
	w := pedido(h, "POST", "/api/youtube/enviar", strings.NewReader(`{"titulo":"x","conteudo_ia":true,"dry_run":true}`), nil)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "monte o vídeo") {
		t.Fatalf("esperava 400 pedindo para montar: %d %s", w.Code, w.Body)
	}
}

// Teste de integração: precisa de ffmpeg e ffprobe no PATH.
func TestMontarDeVerdade(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg ausente")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe ausente")
	}
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "clipes"), 0o755)
	// clipe 1 com áudio, clipe 2 sem áudio e em outra proporção
	gera := func(n int, args ...string) {
		a := append([]string{"-y", "-v", "error"}, args...)
		a = append(a, filepath.Join(dir, "clipes", fmt.Sprintf("tomada%d.mp4", n)))
		if out, err := exec.Command("ffmpeg", a...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v %s", err, out)
		}
	}
	gera(1, "-f", "lavfi", "-i", "testsrc=s=640x360:d=2:r=30", "-f", "lavfi", "-i", "sine=d=2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest")
	gera(2, "-f", "lavfi", "-i", "testsrc2=s=360x640:d=2:r=24", "-c:v", "libx264", "-pix_fmt", "yuv420p")

	if err := Montar(context.Background(), dir, []int{1, 2}, 2, 270, 480, Mix{}); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type,width,height:format=duration", "-of", "default=nw=1", filepath.Join(dir, "curta.mp4")).Output()
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, quer := range []string{"width=270", "height=480", "codec_type=audio"} {
		if !strings.Contains(s, quer) {
			t.Errorf("saída sem %q:\n%s", quer, s)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "trabalho")); err == nil {
		t.Error("pasta de trabalho deveria ser removida")
	}
	if err := Montar(context.Background(), dir, []int{1, 9}, 2, 270, 480, Mix{}); err == nil {
		t.Error("cena sem clipe deveria falhar")
	}
	if err := Montar(context.Background(), dir, []int{1, 1}, 2, 270, 480, Mix{}); err == nil {
		t.Error("cena repetida deveria falhar")
	}
}

func TestOrdenarClipes(t *testing.T) {
	s, h := novoServidor(t)
	// três cenas; a 2 não tem clipe. Cada arquivo guarda o próprio número para conferirmos a troca.
	for _, n := range []int{1, 3} {
		os.MkdirAll(filepath.Dir(s.clipePath(n)), 0o755)
		os.WriteFile(s.clipePath(n), []byte(fmt.Sprintf("clipe-%d", n)), 0o644)
	}
	post := func(corpo string) int {
		return pedido(h, "POST", "/api/clipes/ordem", strings.NewReader(corpo), nil).Code
	}
	// nova ordem: cena 3, cena 1, cena 2  ->  o clipe 3 vai para a posição 1 e o 1 para a 2
	if c := post(`{"ordem":[3,1,2]}`); c != 200 {
		t.Fatalf("ordem válida deu %d", c)
	}
	le := func(n int) string { b, _ := os.ReadFile(s.clipePath(n)); return string(b) }
	if le(1) != "clipe-3" || le(2) != "clipe-1" {
		t.Fatalf("clipes fora de lugar: 1=%q 2=%q", le(1), le(2))
	}
	if _, err := os.Stat(s.clipePath(3)); err == nil {
		t.Fatal("a posição 3 não tinha clipe e deveria ficar vazia")
	}
	for _, ruim := range []string{`{"ordem":[]}`, `{"ordem":[1,1,2]}`, `{"ordem":[1,2,4]}`, `{"ordem":[0,1,2]}`, `isso não é json`} {
		if c := post(ruim); c != 400 {
			t.Fatalf("%s deveria dar 400, veio %d", ruim, c)
		}
	}
}

// Clipes mais curtos que o limite não podem ser esticados: vídeo e áudio têm de terminar juntos.
func TestMontarClipeCurtoNaoEsticaAudio(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg ausente")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe ausente")
	}
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "clipes"), 0o755)
	gera := func(n int, args ...string) {
		a := append([]string{"-y", "-v", "error"}, args...)
		a = append(a, filepath.Join(dir, "clipes", fmt.Sprintf("tomada%d.mp4", n)))
		if out, err := exec.Command("ffmpeg", a...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v %s", err, out)
		}
	}
	// 3 s com áudio e 1 s sem áudio, com limite de 3 s por cena: total esperado 4 s
	gera(1, "-f", "lavfi", "-i", "testsrc=s=320x180:d=3:r=24", "-f", "lavfi", "-i", "sine=d=3", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest")
	gera(2, "-f", "lavfi", "-i", "testsrc2=s=180x320:d=1:r=24", "-c:v", "libx264", "-pix_fmt", "yuv420p")
	if err := Montar(context.Background(), dir, []int{1, 2}, 3, 270, 480, Mix{}); err != nil {
		t.Fatal(err)
	}
	dur := func(stream string) float64 {
		out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", stream, "-show_entries", "stream=duration", "-of", "csv=p=0", filepath.Join(dir, "curta.mp4")).Output()
		if err != nil {
			t.Fatal(err)
		}
		var d float64
		fmt.Sscanf(strings.TrimSpace(string(out)), "%f", &d)
		return d
	}
	v, a := dur("v"), dur("a")
	if v < 3.8 || v > 4.3 {
		t.Errorf("vídeo deveria ter ~4 s, tem %.2f", v)
	}
	if a < v-0.3 || a > v+0.3 {
		t.Errorf("áudio (%.2f s) deveria acompanhar o vídeo (%.2f s)", a, v)
	}
}

func TestApagarClipe(t *testing.T) {
	s, h := novoServidor(t)
	os.MkdirAll(filepath.Dir(s.clipePath(1)), 0o755)
	os.WriteFile(s.clipePath(2), []byte("x"), 0o644)
	if w := pedido(h, "DELETE", "/api/clipes/2", nil, nil); w.Code != 200 {
		t.Fatalf("apagar clipe existente: %d", w.Code)
	}
	if _, err := os.Stat(s.clipePath(2)); err == nil {
		t.Fatal("o clipe deveria ter sido removido")
	}
	if w := pedido(h, "DELETE", "/api/clipes/2", nil, nil); w.Code != 200 {
		t.Fatalf("apagar de novo deveria ser inofensivo, veio %d", w.Code)
	}
	for _, n := range []string{"0", "100", "abc"} {
		if w := pedido(h, "DELETE", "/api/clipes/"+n, nil, nil); w.Code != 400 {
			t.Fatalf("DELETE /api/clipes/%s deveria dar 400, veio %d", n, w.Code)
		}
	}
}
