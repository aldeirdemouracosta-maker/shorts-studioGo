package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuebraTexto(t *testing.T) {
	if got := quebraTexto("um dois três quatro cinco", 10); got != "um dois\ntrês\nquatro\ncinco" {
		t.Errorf("quebra errada: %q", got)
	}
	if got := quebraTexto("  curto  ", 24); got != "curto" {
		t.Errorf("curto: %q", got)
	}
	if got := quebraTexto("", 24); got != "" {
		t.Errorf("vazio: %q", got)
	}
}

func TestValidaAjuste(t *testing.T) {
	ok := []Ajuste{{}, {Inicio: 1.5, Duracao: 2}, {Duracao: 0.5, Transicao: "fade"}, {Transicao: "dissolver", Texto: "oi"}}
	for _, a := range ok {
		if err := validaAjuste(1, a); err != nil {
			t.Errorf("%+v deveria valer: %v", a, err)
		}
	}
	ruins := []Ajuste{{Inicio: -1}, {Inicio: 4000}, {Duracao: 0.2}, {Duracao: 31}, {Duracao: -2}, {Transicao: "zoom"}, {Texto: strings.Repeat("a", 101)},
		{Inicio: math.NaN()}, {Duracao: math.Inf(1)}}
	for _, a := range ruins {
		if err := validaAjuste(1, a); err == nil {
			t.Errorf("%+v deveria falhar", a)
		}
	}
}

func TestEmendas(t *testing.T) {
	durs := []float64{3, 3, 3}
	ts, total, mistura := emendas(durs, make([]Ajuste, 3))
	if mistura || total != 9 || ts[1] != 0 || ts[2] != 0 {
		t.Errorf("só cortes: ts=%v total=%v mistura=%v", ts, total, mistura)
	}
	aj := []Ajuste{{}, {Transicao: "dissolver"}, {}}
	ts, total, mistura = emendas(durs, aj)
	if !mistura || ts[1] != duracaoDissolver || ts[2] != duracaoCorteXfade {
		t.Errorf("com dissolver: ts=%v mistura=%v", ts, mistura)
	}
	if want := 9 - duracaoDissolver - duracaoCorteXfade; math.Abs(total-want) > 1e-9 {
		t.Errorf("total %v, esperado %v", total, want)
	}
	// cena curta limita a mistura à metade da própria duração
	ts, _, _ = emendas([]float64{3, 0.6}, []Ajuste{{}, {Transicao: "dissolver"}})
	if ts[1] > 0.3+1e-9 {
		t.Errorf("mistura deveria caber na cena curta: %v", ts[1])
	}
	// "dissolver" na primeira cena não tem com quem misturar
	if _, _, m := emendas([]float64{2, 2}, []Ajuste{{Transicao: "dissolver"}, {}}); m {
		t.Error("dissolver na primeira cena deveria ser ignorado")
	}
}

func geraClipeTeste(t *testing.T, dir string, n int, args ...string) {
	t.Helper()
	os.MkdirAll(filepath.Join(dir, "clipes"), 0o755)
	a := append([]string{"-y", "-v", "error"}, args...)
	a = append(a, filepath.Join(dir, "clipes", fmt.Sprintf("tomada%d.mp4", n)))
	if out, err := exec.Command("ffmpeg", a...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
}

func duracaoDe(t *testing.T, arquivo, stream string) float64 {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", stream, "-show_entries", "stream=duration", "-of", "csv=p=0", arquivo).Output()
	if err != nil {
		t.Fatal(err)
	}
	var d float64
	fmt.Sscanf(strings.TrimSpace(string(out)), "%f", &d)
	return d
}

const clipeCom = "testsrc=s=320x180:d=%d:r=24"

func clipeComAudio(t *testing.T, dir string, n, seg int) {
	geraClipeTeste(t, dir, n, "-f", "lavfi", "-i", fmt.Sprintf(clipeCom, seg), "-f", "lavfi", "-i", fmt.Sprintf("sine=d=%d", seg),
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest")
}

func TestMontarCorteEDuracaoPorCena(t *testing.T) {
	precisaFFmpeg(t)
	dir := t.TempDir()
	clipeComAudio(t, dir, 1, 5)
	clipeComAudio(t, dir, 2, 3)
	// cena 1: pula 1 s e fica 2 s; cena 2: duração automática (limite 4, clipe tem 3)
	aj := []Ajuste{{Inicio: 1, Duracao: 2}, {}}
	if err := Montar(context.Background(), dir, []int{1, 2}, 4, 270, 480, Mix{}, aj...); err != nil {
		t.Fatal(err)
	}
	saida := filepath.Join(dir, "curta.mp4")
	v, a := duracaoDe(t, saida, "v"), duracaoDe(t, saida, "a")
	if v < 4.8 || v > 5.3 {
		t.Errorf("vídeo deveria ter ~5 s (2 + 3), tem %.2f", v)
	}
	if math.Abs(a-v) > 0.3 {
		t.Errorf("áudio %.2f s deveria acompanhar o vídeo %.2f s", a, v)
	}
	// duração explícita maior que o limite global vale (até 30 s) e é limitada ao que o clipe tem
	if err := Montar(context.Background(), dir, []int{1}, 4, 270, 480, Mix{}, Ajuste{Duracao: 20}); err != nil {
		t.Fatal(err)
	}
	if v := duracaoDe(t, saida, "v"); v < 4.8 || v > 5.3 {
		t.Errorf("duração 20 s deveria ser limitada ao clipe de 5 s, deu %.2f", v)
	}
	if err := Montar(context.Background(), dir, []int{2}, 4, 270, 480, Mix{}, Ajuste{Inicio: 2.9}); err == nil {
		t.Error("início quase no fim do clipe deveria falhar")
	}
	if err := Montar(context.Background(), dir, []int{1, 2}, 4, 270, 480, Mix{}, Ajuste{}); err == nil {
		t.Error("quantidade de ajustes diferente da de cenas deveria falhar")
	}
}

func TestMontarDissolverEFade(t *testing.T) {
	precisaFFmpeg(t)
	dir := t.TempDir()
	clipeComAudio(t, dir, 1, 2)
	clipeComAudio(t, dir, 2, 2)
	geraClipeTeste(t, dir, 3, "-f", "lavfi", "-i", "testsrc2=s=180x320:d=2:r=30", "-c:v", "libx264", "-pix_fmt", "yuv420p") // sem áudio, outro fps
	saida := filepath.Join(dir, "curta.mp4")

	aj := []Ajuste{{}, {Transicao: "dissolver"}, {Transicao: "dissolver"}}
	if err := Montar(context.Background(), dir, []int{1, 2, 3}, 4, 270, 480, Mix{}, aj...); err != nil {
		t.Fatal(err)
	}
	v, a := duracaoDe(t, saida, "v"), duracaoDe(t, saida, "a")
	if want := 6 - 2*duracaoDissolver; v < want-0.2 || v > want+0.2 {
		t.Errorf("com dissolver o vídeo deveria ter ~%.1f s, tem %.2f", want, v)
	}
	if math.Abs(a-v) > 0.3 {
		t.Errorf("áudio %.2f s deveria acompanhar o vídeo %.2f s", a, v)
	}

	aj = []Ajuste{{Transicao: "fade"}, {Transicao: "dissolver"}, {Transicao: "fade"}}
	if err := Montar(context.Background(), dir, []int{1, 2, 3}, 4, 270, 480, Mix{}, aj...); err != nil {
		t.Fatal(err)
	}
	t.Logf("sem música: v=%.2f a=%.2f", duracaoDe(t, saida, "v"), duracaoDe(t, saida, "a"))
	// fade com música: a duração usada na mistura é a real (com a mistura descontada)
	os.MkdirAll(filepath.Join(dir, "musicas"), 0o755)
	if out, err := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "sine=f=440:d=6", "-f", "wav", musicaPath(dir, 1)).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	mix := Mix{Musicas: []Musica{{N: 1, Inicio: 0, Volume: 50, Repetir: true}}}
	aj = []Ajuste{{Transicao: "fade"}, {Transicao: "dissolver"}, {Transicao: "fade"}}
	if err := Montar(context.Background(), dir, []int{1, 2, 3}, 4, 270, 480, mix, aj...); err != nil {
		t.Fatal(err)
	}
	v, a = duracaoDe(t, saida, "v"), duracaoDe(t, saida, "a")
	if math.Abs(a-v) > 0.3 {
		t.Errorf("com música: áudio %.2f s e vídeo %.2f s deveriam coincidir", a, v)
	}
}

// luminosidade média da faixa onde a legenda aparece
func brilhoFaixa(t *testing.T, arquivo string) float64 {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-v", "error", "-i", arquivo, "-frames:v", "1",
		"-vf", "crop=iw:ih*0.2:0:ih*0.65,scale=1:1,format=gray", "-f", "rawvideo", "-").Output()
	if err != nil || len(out) < 1 {
		t.Fatalf("não consegui ler o quadro: %v", err)
	}
	return float64(out[0])
}

func TestMontarTextoNaTela(t *testing.T) {
	precisaFFmpeg(t)
	if acharFonte() == "" {
		t.Skip("nenhuma fonte TrueType no sistema")
	}
	dir := t.TempDir()
	clipeComAudio(t, dir, 1, 2)
	saida := filepath.Join(dir, "curta.mp4")
	if err := Montar(context.Background(), dir, []int{1}, 2, 540, 960, Mix{}); err != nil {
		t.Fatal(err)
	}
	sem := brilhoFaixa(t, saida)
	// acentos, aspas e dois-pontos: o texto vai por arquivo, sem escapes no filtro
	txt := "Elias dormiu: “levanta-te e come”, disse o anjo — ação!"
	if err := Montar(context.Background(), dir, []int{1}, 2, 540, 960, Mix{}, Ajuste{Texto: txt}); err != nil {
		t.Fatal(err)
	}
	com := brilhoFaixa(t, saida)
	if com == sem {
		t.Errorf("a faixa da legenda deveria mudar com o texto (sem=%v com=%v)", sem, com)
	}
	if _, err := os.Stat(filepath.Join(dir, "trabalho")); err == nil {
		t.Error("pasta de trabalho deveria ser removida")
	}
}

func TestMontarSemFonteDaErroClaro(t *testing.T) {
	precisaFFmpeg(t)
	dir := t.TempDir()
	clipeComAudio(t, dir, 1, 2)
	t.Setenv("ESTUDIO_FONTE", filepath.Join(dir, "nao-existe.ttf"))
	t.Setenv("WINDIR", filepath.Join(dir, "vazio"))
	t.Setenv("PATH", os.Getenv("PATH")) // mantém ffmpeg
	if acharFonte() != "" {
		t.Skip("o sistema tem fonte em outro lugar")
	}
	err := Montar(context.Background(), dir, []int{1}, 2, 270, 480, Mix{}, Ajuste{Texto: "oi"})
	if err == nil || !strings.Contains(err.Error(), "ESTUDIO_FONTE") {
		t.Errorf("deveria explicar como indicar a fonte: %v", err)
	}
}

func TestMontarViaAPIComAjustes(t *testing.T) {
	precisaFFmpeg(t)
	s, h := novoServidor(t)
	os.MkdirAll(filepath.Dir(s.clipePath(1)), 0o755)
	if out, err := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc=s=160x90:d=4:r=24",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", s.clipePath(1)).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	corpo := `{"cenas":[1],"segundos":4,"ajustes":[{"inicio":1,"duracao":1.5,"transicao":"fade","texto":""}]}`
	w := pedido(h, "POST", "/api/montar", strings.NewReader(corpo), map[string]string{"Content-Type": "application/json"})
	if w.Code != 200 {
		t.Fatalf("montar: %d %s", w.Code, w.Body)
	}
	if v := duracaoDe(t, filepath.Join(s.dir(), "curta.mp4"), "v"); v < 1.3 || v > 1.7 {
		t.Errorf("vídeo deveria ter ~1,5 s, tem %.2f", v)
	}
	// ajuste inválido volta como 400 com mensagem
	ruim := `{"cenas":[1],"segundos":4,"ajustes":[{"transicao":"zoom"}]}`
	w = pedido(h, "POST", "/api/montar", strings.NewReader(ruim), map[string]string{"Content-Type": "application/json"})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "transição") {
		t.Errorf("transição inválida deveria dar 400: %d %s", w.Code, w.Body)
	}
}
