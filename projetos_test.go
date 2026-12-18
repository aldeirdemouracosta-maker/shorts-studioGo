package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func falsoMP4() []byte { return append([]byte{0, 0, 0, 0x18}, []byte("ftypmp42....")...) }

func listaProj(t *testing.T, h http.Handler) []resumoProjeto {
	t.Helper()
	var v struct {
		Projetos []resumoProjeto `json:"projetos"`
	}
	w := pedido(h, "GET", "/api/projetos", nil, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err, w.Body.String())
	}
	return v.Projetos
}

func idDe(t *testing.T, corpo []byte) string {
	t.Helper()
	var v struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(corpo, &v) != nil || v.ID == "" {
		t.Fatalf("resposta sem id: %s", corpo)
	}
	return v.ID
}

func TestProjetosCicloDeVida(t *testing.T) {
	s, h := novoServidor(t)
	if ps := listaProj(t, h); len(ps) != 1 || ps[0].ID != "padrao" || !ps[0].Atual {
		t.Fatalf("deveria começar com o projeto 'padrao' aberto: %+v", ps)
	}
	// salva algo no projeto padrão
	pedido(h, "PUT", "/api/projeto", strings.NewReader(`{"nome":"Primeiro","cenas":[{},{}]}`), nil)

	w := pedido(h, "POST", "/api/projetos", strings.NewReader(`{"nome":"Segundo Vídeo!"}`), nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	novo := idDe(t, w.Body.Bytes())
	if !strings.HasPrefix(novo, "segundo-video-") {
		t.Errorf("id inesperado: %s", novo)
	}
	// o novo projeto ficou aberto e é independente do primeiro
	if g := pedido(h, "GET", "/api/projeto", nil, nil).Body.String(); !strings.Contains(g, "Segundo") {
		t.Errorf("projeto aberto deveria ser o novo: %s", g)
	}
	pedido(h, "PUT", "/api/projeto", strings.NewReader(`{"nome":"Segundo","cenas":[{}]}`), nil)

	// abrir de volta
	if w := pedido(h, "POST", "/api/projetos/padrao/abrir", nil, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if g := pedido(h, "GET", "/api/projeto", nil, nil).Body.String(); !strings.Contains(g, "Primeiro") {
		t.Errorf("deveria voltar ao primeiro: %s", g)
	}
	if w := pedido(h, "POST", "/api/projetos/nao-existe/abrir", nil, nil); w.Code != 404 {
		t.Errorf("id inexistente deveria dar 404, veio %d", w.Code)
	}
	if w := pedido(h, "POST", "/api/projetos/..%2F..%2Fx/abrir", nil, nil); w.Code != 404 && w.Code != 400 {
		t.Errorf("id malicioso deveria ser recusado, veio %d", w.Code)
	}

	// renomear e duplicar
	if w := pedido(h, "PUT", "/api/projetos/"+novo+"/nome", strings.NewReader(`{"nome":"Renomeado"}`), nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	w = pedido(h, "POST", "/api/projetos/padrao/duplicar", nil, nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	copia := idDe(t, w.Body.Bytes())
	var achou resumoProjeto
	for _, p := range listaProj(t, h) {
		if p.ID == copia {
			achou = p
		}
	}
	if achou.Nome != "Primeiro (cópia)" || achou.Cenas != 2 {
		t.Errorf("cópia inesperada: %+v", achou)
	}

	// excluir o projeto aberto escolhe outro
	if w := pedido(h, "DELETE", "/api/projetos/padrao", nil, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if _, err := os.Stat(s.projDir("padrao")); err == nil {
		t.Error("pasta do projeto deveria ter sumido")
	}
	ps := listaProj(t, h)
	abertos := 0
	for _, p := range ps {
		if p.Atual {
			abertos++
		}
	}
	if len(ps) != 2 || abertos != 1 {
		t.Errorf("depois de excluir: %+v", ps)
	}
}

func TestMesclarSemVideo(t *testing.T) {
	s, h := novoServidor(t)
	pedido(h, "PUT", "/api/projeto", strings.NewReader(`{"nome":"A","estilo":"estilo A","cenas":[{"plano":"a1"},{"plano":"a2"}]}`), nil)
	os.WriteFile(s.clipePath(2), falsoMP4(), 0o644) // clipe da cena 2 do projeto A

	w := pedido(h, "POST", "/api/projetos", strings.NewReader(`{"nome":"B"}`), nil)
	b := idDe(t, w.Body.Bytes())
	pedido(h, "PUT", "/api/projeto", strings.NewReader(`{"nome":"B","cenas":[{"plano":"b1"}]}`), nil)
	os.WriteFile(s.clipePath(1), falsoMP4(), 0o644) // clipe da cena 1 do projeto B

	w = pedido(h, "POST", "/api/projetos/mesclar", strings.NewReader(fmt.Sprintf(`{"ids":["padrao","%s"],"nome":"A+B"}`, b)), nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	novo := idDe(t, w.Body.Bytes())
	if !strings.Contains(w.Body.String(), "aviso") {
		t.Error("sem vídeos finais deveria avisar que só cenas e clipes foram mesclados")
	}
	pb, _ := os.ReadFile(filepath.Join(s.projDir(novo), "projeto.json"))
	var p struct {
		Nome   string `json:"nome"`
		Estilo string `json:"estilo"`
		Cenas  []struct {
			Plano string `json:"plano"`
		} `json:"cenas"`
	}
	json.Unmarshal(pb, &p)
	if p.Nome != "A+B" || p.Estilo != "estilo A" || len(p.Cenas) != 3 || p.Cenas[2].Plano != "b1" {
		t.Fatalf("projeto mesclado inesperado: %s", pb)
	}
	// clipes renumerados: A2 -> 2, B1 -> 3; A1 não existia
	for n, quer := range map[int]bool{1: false, 2: true, 3: true} {
		_, err := os.Stat(filepath.Join(s.projDir(novo), "clipes", fmt.Sprintf("tomada%d.mp4", n)))
		if (err == nil) != quer {
			t.Errorf("tomada%d existe=%v, esperado %v", n, err == nil, quer)
		}
	}
	// validações
	for _, corpo := range []string{`{"ids":["padrao"],"nome":"x"}`, `{"ids":["padrao","padrao"],"nome":"x"}`, `{"ids":["padrao","nao-existe"],"nome":"x"}`, `{"ids":["padrao","` + b + `"],"nome":" "}`} {
		if w := pedido(h, "POST", "/api/projetos/mesclar", strings.NewReader(corpo), nil); w.Code != 400 {
			t.Errorf("%s deveria dar 400, veio %d", corpo, w.Code)
		}
	}
}

func geraMP4(t *testing.T, destino string, args ...string) {
	t.Helper()
	a := append([]string{"-y", "-v", "error"}, args...)
	a = append(a, destino)
	if out, err := exec.Command("ffmpeg", a...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
}

func duracao(t *testing.T, arq string) float64 {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", arq).Output()
	if err != nil {
		t.Fatal(err)
	}
	d, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	return d
}

func precisaFFmpeg(t *testing.T) {
	t.Helper()
	for _, b := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip(b + " ausente")
		}
	}
}

func TestMesclarJuntaVideosFinais(t *testing.T) {
	precisaFFmpeg(t)
	s, h := novoServidor(t)
	mk := func(id string, seg int) {
		os.MkdirAll(filepath.Join(s.projDir(id), "clipes"), 0o755)
		pj := filepath.Join(s.projDir(id), "projeto.json")
		os.WriteFile(pj, []byte(`{"nome":"`+id+`","cenas":[{}]}`), 0o644)
		geraMP4(t, filepath.Join(s.projDir(id), "clipes", "tomada1.mp4"), "-f", "lavfi", "-i", fmt.Sprintf("testsrc=s=270x480:d=%d:r=24", seg), "-c:v", "libx264", "-pix_fmt", "yuv420p")
		if err := Montar(context.Background(), s.projDir(id), []int{1}, seg, 270, 480, Mix{}); err != nil {
			t.Fatal(err)
		}
	}
	mk("um", 2)
	mk("dois", 3)
	w := pedido(h, "POST", "/api/projetos/mesclar", strings.NewReader(`{"ids":["um","dois"],"nome":"Juntos"}`), nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"video":true`) {
		t.Fatalf("mesclagem com vídeo: %d %s", w.Code, w.Body)
	}
	novo := idDe(t, w.Body.Bytes())
	if d := duracao(t, filepath.Join(s.projDir(novo), "curta.mp4")); d < 4.8 || d > 5.3 {
		t.Errorf("duração do vídeo mesclado = %.2f s, esperado ~5", d)
	}
}

func TestMusicaDeFundo(t *testing.T) {
	precisaFFmpeg(t)
	s, h := novoServidor(t)

	// envio: aceita áudio, recusa texto
	mp3 := filepath.Join(t.TempDir(), "som.mp3")
	geraMP4(t, mp3, "-f", "lavfi", "-i", "sine=f=440:d=1", "-c:a", "libmp3lame")
	dados, _ := os.ReadFile(mp3)
	body, ct := multipartCampo(t, "musica", dados)
	if w := pedido(h, "POST", "/api/musicas/1", body, map[string]string{"Content-Type": ct}); w.Code != 200 {
		t.Fatalf("envio de música: %d %s", w.Code, w.Body)
	}
	body, ct = multipartCampo(t, "musica", []byte("não é áudio"))
	if w := pedido(h, "POST", "/api/musicas/2", body, map[string]string{"Content-Type": ct}); w.Code != 400 {
		t.Fatalf("texto deveria dar 400, veio %d", w.Code)
	}
	if w := pedido(h, "GET", "/api/musicas", nil, nil); !strings.Contains(w.Body.String(), `[1]`) {
		t.Errorf("lista de músicas: %s", w.Body)
	}

	// clipe sem áudio (fica silencioso) + música: o resultado precisa ter som
	dir := s.dir()
	geraMP4(t, filepath.Join(dir, "clipes", "tomada1.mp4"), "-f", "lavfi", "-i", "testsrc=s=270x480:d=4:r=24", "-c:v", "libx264", "-pix_fmt", "yuv420p")
	zero := 0
	mix := Mix{VolOriginal: &zero, Musicas: []Musica{{N: 1, Inicio: 1, Volume: 80, Repetir: true}}}
	if err := Montar(context.Background(), dir, []int{1}, 4, 270, 480, mix); err != nil {
		t.Fatal(err)
	}
	if d := duracao(t, filepath.Join(dir, "curta.mp4")); d < 3.8 || d > 4.3 {
		t.Errorf("duração = %.2f, esperado ~4 (a música não pode esticar o vídeo)", d)
	}
	out, _ := exec.Command("ffmpeg", "-v", "info", "-i", filepath.Join(dir, "curta.mp4"), "-af", "volumedetect", "-f", "null", "-").CombinedOutput()
	m := regexp.MustCompile(`max_volume: (-?[\d.]+) dB`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("sem medida de volume: %s", out)
	}
	if db, _ := strconv.ParseFloat(string(m[1]), 64); db < -30 {
		t.Errorf("a música deveria estar audível, max_volume = %.1f dB", db)
	}

	// validações
	casos := map[string]Mix{
		"música inexistente": {Musicas: []Musica{{N: 9, Volume: 50}}},
		"volume alto":        {Musicas: []Musica{{N: 1, Volume: 150}}},
		"início fora":        {Musicas: []Musica{{N: 1, Volume: 50, Inicio: 99}}},
	}
	for nome, c := range casos {
		if err := Montar(context.Background(), dir, []int{1}, 4, 270, 480, c); err == nil {
			t.Errorf("%s deveria falhar", nome)
		}
	}
	muitas := Mix{}
	for i := 0; i < maxMusicas+1; i++ {
		muitas.Musicas = append(muitas.Musicas, Musica{N: 1, Volume: 10})
	}
	if err := Montar(context.Background(), dir, []int{1}, 4, 270, 480, muitas); err == nil {
		t.Error("mais de 10 músicas deveria falhar")
	}
}

func TestFiltroMusicas(t *testing.T) {
	f := filtroMusicas(Mix{Musicas: []Musica{{N: 1, Inicio: 2.5, Volume: 60}, {N: 2, Inicio: 0, Volume: 30}}}, 24)
	for _, quer := range []string{"[0:a]volume=1.00[a0]", "adelay=2500|2500[m0]", "volume=0.60", "volume=0.30", "amix=inputs=3:duration=first:normalize=0", "afade=t=out:st=23.00:d=1[af]"} {
		if !strings.Contains(f, quer) {
			t.Errorf("filtro sem %q:\n%s", quer, f)
		}
	}
}

func multipartCampo(t *testing.T, campo string, conteudo []byte) (*bytes.Buffer, string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	fw, _ := mw.CreateFormFile(campo, "arquivo")
	fw.Write(conteudo)
	mw.Close()
	return &b, mw.FormDataContentType()
}
