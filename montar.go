package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Montar normaliza cada clipe (tamanho, 24 fps, áudio AAC), corta em `segundos` (ou na duração pedida em
// cada Ajuste) e junta tudo em <dataDir>/curta.mp4. Clipes sem áudio ganham trilha silenciosa para o
// concat não quebrar. `aj` é opcional: vazio ou com uma entrada por cena, na mesma ordem de `cenas`.
func Montar(ctx context.Context, dataDir string, cenas []int, segundos, largura, altura int, mix Mix, aj ...Ajuste) error {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return errors.New("FFmpeg não encontrado no PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		return errors.New("ffprobe não encontrado no PATH")
	}
	if len(cenas) == 0 {
		return errors.New("nenhuma cena com clipe para montar")
	}
	if segundos < 1 || segundos > 30 {
		return errors.New("segundos deve estar entre 1 e 30")
	}
	if len(aj) == 0 {
		aj = make([]Ajuste, len(cenas))
	} else if len(aj) != len(cenas) {
		return errors.New("os ajustes não correspondem às cenas")
	}
	visto := map[int]bool{}
	precisaFonte := false
	for i, n := range cenas {
		if n < 1 || n > 99 || visto[n] {
			return fmt.Errorf("cena inválida ou repetida: %d", n)
		}
		visto[n] = true
		if _, err := os.Stat(filepath.Join(dataDir, "clipes", fmt.Sprintf("tomada%d.mp4", n))); err != nil {
			return fmt.Errorf("a cena %d não tem clipe", n)
		}
		if err := validaAjuste(n, aj[i]); err != nil {
			return err
		}
		aj[i].Texto = strings.TrimSpace(aj[i].Texto)
		if aj[i].Texto != "" {
			precisaFonte = true
		}
	}
	fonte := ""
	if precisaFonte {
		if fonte = acharFonte(); fonte == "" {
			return errors.New("não achei uma fonte TrueType para o texto na tela; defina ESTUDIO_FONTE com o caminho de um arquivo .ttf")
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()

	// trecho de cada cena: começa em `ini`, dura `durs[i]` (nunca mais que o clipe tem)
	inis := make([]float64, len(cenas))
	durs := make([]float64, len(cenas))
	for i, n := range cenas {
		real := duracaoReal(ctx, filepath.Join(dataDir, "clipes", fmt.Sprintf("tomada%d.mp4", n)))
		ini, quer := aj[i].Inicio, float64(segundos)
		if aj[i].Duracao > 0 {
			quer = aj[i].Duracao
		}
		if real > 0 {
			if ini > real-0.3 {
				return fmt.Errorf("cena %d: o início (%.1f s) passa do fim do clipe (%.1f s)", n, ini, real)
			}
			quer = math.Min(quer, real-ini)
		}
		inis[i], durs[i] = ini, math.Round(quer*1000)/1000
	}
	ts, total, comMistura := emendas(durs, aj)
	if len(cenas) < 2 {
		comMistura = false
	}
	if err := validaMix(dataDir, total, mix); err != nil {
		return err
	}

	trab := filepath.Join(dataDir, "trabalho")
	_ = os.RemoveAll(trab)
	if err := os.MkdirAll(trab, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(trab)
	if fonte != "" {
		if err := copiaArquivo(fonte, filepath.Join(trab, "fonte.ttf")); err != nil {
			return fmt.Errorf("não consegui usar a fonte: %w", err)
		}
	}

	base := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,fps=24",
		largura, altura, largura, altura)
	var lista strings.Builder
	var entradas []string
	for i, n := range cenas {
		in := filepath.Join(dataDir, "clipes", fmt.Sprintf("tomada%d.mp4", n))
		saida := fmt.Sprintf("n%03d.mp4", i)
		d := durs[i]
		filtro := base
		if aj[i].Texto != "" {
			arq := fmt.Sprintf("t%03d.txt", i)
			if err := os.WriteFile(filepath.Join(trab, arq), []byte(quebraTexto(aj[i].Texto, 24)), 0o644); err != nil {
				return err
			}
			tam := largura / 18
			filtro += fmt.Sprintf(",drawtext=fontfile=fonte.ttf:textfile=%s:fontsize=%d:fontcolor=white:box=1:boxcolor=black@0.55:boxborderw=%d:line_spacing=%d:x=(w-text_w)/2:y=h*0.72",
				arq, tam, tam/3, tam/8)
		}
		fade := math.Min(0.4, d/3)
		if aj[i].Transicao == "fade" {
			filtro += fmt.Sprintf(",fade=t=in:st=0:d=%.2f,fade=t=out:st=%.3f:d=%.2f", fade, d-fade, fade)
		}
		filtro += ",format=yuv420p"
		dur := fmt.Sprintf("%.3f", d)
		args := []string{"-y", "-v", "error"}
		if inis[i] > 0 {
			args = append(args, "-ss", fmt.Sprintf("%.3f", inis[i]))
		}
		args = append(args, "-i", in)
		if temAudio(ctx, in) {
			af := "apad"
			if aj[i].Transicao == "fade" {
				af = fmt.Sprintf("afade=t=in:d=%.2f,afade=t=out:st=%.3f:d=%.2f,apad", fade, d-fade, fade)
			}
			args = append(args, "-t", dur, "-vf", filtro, "-map", "0:v:0", "-map", "0:a:0", "-af", af, "-ar", "44100", "-ac", "2")
		} else {
			args = append(args, "-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-t", dur, "-vf", filtro,
				"-map", "0:v:0", "-map", "1:a:0", "-ar", "44100", "-ac", "2")
		}
		args = append(args, "-c:v", "libx264", "-crf", "18", "-preset", "veryfast", "-c:a", "aac", "-t", dur,
			filepath.Join(trab, saida))
		if err := rodaFFmpegEm(ctx, trab, args...); err != nil {
			return fmt.Errorf("falha ao preparar a cena %d: %w", n, err)
		}
		fmt.Fprintf(&lista, "file '%s'\n", saida)
		entradas = append(entradas, "-i", filepath.Join(trab, saida))
	}

	tmp := filepath.Join(dataDir, "curta.tmp.mp4")
	if comMistura {
		args := append([]string{"-y", "-v", "error"}, entradas...)
		fc := filtroEmendas(durs, ts)
		args = append(args, "-filter_complex", fc, "-map", fmt.Sprintf("[v%d]", len(cenas)-1), "-map", fmt.Sprintf("[a%d]", len(cenas)-1),
			"-c:v", "libx264", "-crf", "18", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart", tmp)
		if err := rodaFFmpegEm(ctx, trab, args...); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("falha ao misturar as cenas: %w", err)
		}
	} else {
		listaPath := filepath.Join(trab, "lista.txt")
		if err := os.WriteFile(listaPath, []byte(lista.String()), 0o644); err != nil {
			return err
		}
		if err := rodaFFmpeg(ctx, "-y", "-v", "error", "-f", "concat", "-safe", "0", "-i", listaPath,
			"-c", "copy", "-movflags", "+faststart", tmp); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("falha ao juntar os clipes: %w", err)
		}
	}
	if len(mix.Musicas) > 0 {
		misturado, err := misturaMusicas(ctx, dataDir, tmp, total, mix)
		os.Remove(tmp)
		if err != nil {
			return err
		}
		tmp = misturado
	}
	return os.Rename(tmp, filepath.Join(dataDir, "curta.mp4"))
}

// Musica é uma faixa de fundo: começa em `Inicio` segundos, com volume 0 a 100.
// Com Repetir, toca em loop até o fim do vídeo.
type Musica struct {
	N       int     `json:"n"`
	Inicio  float64 `json:"inicio"`
	Volume  int     `json:"volume"`
	Repetir bool    `json:"repetir"`
}

// Mix reúne as faixas de fundo e o volume do áudio original dos clipes (padrão 100).
type Mix struct {
	Musicas     []Musica
	VolOriginal *int
}

const maxMusicas = 10

func musicaPath(dataDir string, n int) string {
	return filepath.Join(dataDir, "musicas", fmt.Sprintf("musica%d.audio", n))
}

func validaMix(dataDir string, dur float64, mix Mix) error {
	if len(mix.Musicas) > maxMusicas {
		return fmt.Errorf("no máximo %d músicas de fundo", maxMusicas)
	}
	if mix.VolOriginal != nil && (*mix.VolOriginal < 0 || *mix.VolOriginal > 100) {
		return errors.New("volume do áudio original deve estar entre 0 e 100")
	}
	for _, m := range mix.Musicas {
		switch {
		case m.N < 1 || m.N > 99:
			return fmt.Errorf("música inválida: %d", m.N)
		case m.Volume < 0 || m.Volume > 100:
			return fmt.Errorf("volume da música %d deve estar entre 0 e 100", m.N)
		case m.Inicio < 0 || m.Inicio >= dur:
			return fmt.Errorf("a música %d começa fora do vídeo (0 a %.0f s)", m.N, dur)
		}
		if _, err := os.Stat(musicaPath(dataDir, m.N)); err != nil {
			return fmt.Errorf("a música %d não foi enviada", m.N)
		}
	}
	return nil
}

// filtroMusicas monta o filtro do FFmpeg: [0:a] é o áudio dos clipes e [1:a], [2:a]... as músicas.
func filtroMusicas(mix Mix, dur float64) string {
	vo := 100
	if mix.VolOriginal != nil {
		vo = *mix.VolOriginal
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[0:a]volume=%.2f[a0];", float64(vo)/100)
	rotulos := "[a0]"
	for i, m := range mix.Musicas {
		ms := int(m.Inicio * 1000)
		fmt.Fprintf(&b, "[%d:a]aresample=44100,aformat=channel_layouts=stereo,volume=%.2f,afade=t=in:d=1,adelay=%d|%d[m%d];",
			i+1, float64(m.Volume)/100, ms, ms, i)
		rotulos += fmt.Sprintf("[m%d]", i)
	}
	fim := dur - 1
	if fim < 0 {
		fim = 0
	}
	fmt.Fprintf(&b, "%samix=inputs=%d:duration=first:normalize=0,alimiter=limit=0.97,afade=t=out:st=%.2f:d=1[af]",
		rotulos, len(mix.Musicas)+1, fim)
	return b.String()
}

func misturaMusicas(ctx context.Context, dataDir, video string, dur float64, mix Mix) (string, error) {
	if err := validaMix(dataDir, dur, mix); err != nil {
		return "", err
	}
	args := []string{"-y", "-v", "error", "-i", video}
	for _, m := range mix.Musicas {
		if m.Repetir {
			args = append(args, "-stream_loop", "-1")
		}
		args = append(args, "-i", musicaPath(dataDir, m.N))
	}
	saida := filepath.Join(dataDir, "curta.musica.mp4")
	args = append(args, "-filter_complex", filtroMusicas(mix, dur), "-map", "0:v", "-map", "[af]",
		"-c:v", "copy", "-c:a", "aac", "-b:a", "192k", "-t", fmt.Sprintf("%.2f", dur), "-movflags", "+faststart", saida)
	if err := rodaFFmpeg(ctx, args...); err != nil {
		os.Remove(saida)
		return "", fmt.Errorf("falha ao misturar a música: %w", err)
	}
	return saida, nil
}

// duracaoClipe devolve a duração do clipe limitada a `max`; se o ffprobe não souber, usa `max`.
func duracaoClipe(ctx context.Context, arquivo string, max float64) float64 {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration",
		"-of", "csv=p=0", arquivo).Output()
	if err != nil {
		return max
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || d < 0.1 || d > max {
		return max
	}
	return d
}

func temAudio(ctx context.Context, arquivo string) bool {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "a",
		"-show_entries", "stream=index", "-of", "csv=p=0", arquivo).Output()
	return err == nil && len(bytes.TrimSpace(out)) > 0
}

// duracaoReal devolve a duração do arquivo em segundos, ou 0 se o ffprobe não souber.
func duracaoReal(ctx context.Context, arquivo string) float64 {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration",
		"-of", "csv=p=0", arquivo).Output()
	if err != nil {
		return 0
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || d < 0.1 {
		return 0
	}
	return d
}

func rodaFFmpeg(ctx context.Context, args ...string) error { return rodaFFmpegEm(ctx, "", args...) }

// rodaFFmpegEm roda o FFmpeg dentro de `dir` (caminhos relativos nos filtros, como a fonte do texto).
func rodaFFmpegEm(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}
