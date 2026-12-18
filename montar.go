package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Montar normaliza cada clipe (tamanho, 24 fps, áudio AAC), corta em `segundos` e junta
// tudo em <dataDir>/curta.mp4. Clipes sem áudio ganham trilha silenciosa para o concat não quebrar.
func Montar(ctx context.Context, dataDir string, cenas []int, segundos, largura, altura int) error {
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
	visto := map[int]bool{}
	for _, n := range cenas {
		if n < 1 || n > 99 || visto[n] {
			return fmt.Errorf("cena inválida ou repetida: %d", n)
		}
		visto[n] = true
		if _, err := os.Stat(filepath.Join(dataDir, "clipes", fmt.Sprintf("tomada%d.mp4", n))); err != nil {
			return fmt.Errorf("a cena %d não tem clipe", n)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()

	trab := filepath.Join(dataDir, "trabalho")
	_ = os.RemoveAll(trab)
	if err := os.MkdirAll(trab, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(trab)

	filtro := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,fps=24,format=yuv420p",
		largura, altura, largura, altura)
	dur := fmt.Sprint(segundos)

	var lista strings.Builder
	for i, n := range cenas {
		in := filepath.Join(dataDir, "clipes", fmt.Sprintf("tomada%d.mp4", n))
		saida := fmt.Sprintf("n%03d.mp4", i)
		args := []string{"-y", "-v", "error", "-i", in}
		if temAudio(ctx, in) {
			args = append(args, "-t", dur, "-vf", filtro, "-map", "0:v:0", "-map", "0:a:0",
				"-af", "apad", "-ar", "44100", "-ac", "2")
		} else {
			args = append(args, "-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-t", dur, "-vf", filtro,
				"-map", "0:v:0", "-map", "1:a:0", "-ar", "44100", "-ac", "2")
		}
		args = append(args, "-c:v", "libx264", "-crf", "18", "-preset", "veryfast", "-c:a", "aac", "-t", dur,
			filepath.Join(trab, saida))
		if err := rodaFFmpeg(ctx, args...); err != nil {
			return fmt.Errorf("falha ao preparar a cena %d: %w", n, err)
		}
		fmt.Fprintf(&lista, "file '%s'\n", saida)
	}

	listaPath := filepath.Join(trab, "lista.txt")
	if err := os.WriteFile(listaPath, []byte(lista.String()), 0o644); err != nil {
		return err
	}
	tmp := filepath.Join(dataDir, "curta.tmp.mp4")
	if err := rodaFFmpeg(ctx, "-y", "-v", "error", "-f", "concat", "-safe", "0", "-i", listaPath,
		"-c", "copy", "-movflags", "+faststart", tmp); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("falha ao juntar os clipes: %w", err)
	}
	return os.Rename(tmp, filepath.Join(dataDir, "curta.mp4"))
}

func temAudio(ctx context.Context, arquivo string) bool {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "a",
		"-show_entries", "stream=index", "-of", "csv=p=0", arquivo).Output()
	return err == nil && len(bytes.TrimSpace(out)) > 0
}

func rodaFFmpeg(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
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
