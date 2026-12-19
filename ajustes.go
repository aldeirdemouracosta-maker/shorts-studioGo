package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

// Ajuste são as escolhas de edição de uma cena, na mesma posição de `cenas` em Montar.
// Tudo é opcional: o valor vazio mantém o comportamento padrão (clipe inteiro até `segundos`, corte seco, sem texto).
type Ajuste struct {
	Inicio    float64 `json:"inicio"`    // segundos cortados do começo do clipe
	Duracao   float64 `json:"duracao"`   // 0 = automática; senão 0,5 a 30 s
	Transicao string  `json:"transicao"` // "", "corte", "fade" (sai e entra do preto) ou "dissolver" (mistura com a cena anterior)
	Texto     string  `json:"texto"`     // legenda fixa na tela durante a cena
}

const (
	duracaoDissolver  = 0.5   // segundos de mistura entre duas cenas
	duracaoCorteXfade = 0.084 // dois quadros a 24 fps: emenda "corte" quando outra emenda do v�deo � dissolver
	maxTextoTela      = 100
)

func validaAjuste(n int, a Ajuste) error {
	switch {
	case math.IsNaN(a.Inicio) || math.IsInf(a.Inicio, 0) || a.Inicio < 0 || a.Inicio > 3600:
		return fmt.Errorf("cena %d: o início deve estar entre 0 e 3600 s", n)
	case math.IsNaN(a.Duracao) || math.IsInf(a.Duracao, 0) || a.Duracao < 0 || (a.Duracao != 0 && (a.Duracao < 0.5 || a.Duracao > 30)):
		return fmt.Errorf("cena %d: a duração deve ser 0 (automática) ou de 0,5 a 30 s", n)
	}
	switch a.Transicao {
	case "", "corte", "fade", "dissolver":
	default:
		return fmt.Errorf("cena %d: transição desconhecida %q", n, a.Transicao)
	}
	if utf8.RuneCountInString(a.Texto) > maxTextoTela {
		return fmt.Errorf("cena %d: o texto na tela passa de %d caracteres", n, maxTextoTela)
	}
	return nil
}

// quebraTexto separa o texto em linhas de até `max` caracteres, sem cortar palavras.
func quebraTexto(t string, max int) string {
	palavras := strings.Fields(t)
	var linhas []string
	atual := ""
	for _, p := range palavras {
		if atual != "" && utf8.RuneCountInString(atual)+1+utf8.RuneCountInString(p) > max {
			linhas = append(linhas, atual)
			atual = p
			continue
		}
		if atual == "" {
			atual = p
		} else {
			atual += " " + p
		}
	}
	if atual != "" {
		linhas = append(linhas, atual)
	}
	return strings.Join(linhas, "\n")
}

// acharFonte procura uma fonte TrueType para o texto na tela; ESTUDIO_FONTE tem prioridade.
func acharFonte() string {
	cand := []string{os.Getenv("ESTUDIO_FONTE")}
	switch runtime.GOOS {
	case "windows":
		d := os.Getenv("WINDIR")
		if d == "" {
			d = `C:\Windows`
		}
		for _, f := range []string{"arialbd.ttf", "arial.ttf", "segoeuib.ttf", "segoeui.ttf"} {
			cand = append(cand, filepath.Join(d, "Fonts", f))
		}
	case "darwin":
		cand = append(cand, "/System/Library/Fonts/Supplemental/Arial Bold.ttf", "/Library/Fonts/Arial.ttf", "/System/Library/Fonts/Supplemental/Arial.ttf")
	default:
		cand = append(cand,
			"/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf", "/usr/share/fonts/TTF/DejaVuSans-Bold.ttf",
			"/usr/share/fonts/dejavu/DejaVuSans-Bold.ttf", "/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf",
			"/usr/share/fonts/liberation/LiberationSans-Bold.ttf", "/usr/share/fonts/truetype/freefont/FreeSansBold.ttf")
	}
	for _, c := range cand {
		if c != "" && fileExists(c) {
			return c
		}
	}
	return ""
}

// emendas calcula, para cada cena a partir da segunda, quantos segundos ela se mistura com a anterior,
// e a duração total do vídeo. Sem nenhum "dissolver" tudo é corte seco (0 s) e o total é a soma simples.
func emendas(durs []float64, aj []Ajuste) (ts []float64, total float64, comMistura bool) {
	ts = make([]float64, len(durs))
	for i := range aj {
		if i > 0 && aj[i].Transicao == "dissolver" {
			comMistura = true
		}
	}
	if len(durs) == 0 {
		return ts, 0, false
	}
	cur := durs[0]
	for i := 1; i < len(durs); i++ {
		if comMistura {
			t := duracaoCorteXfade
			if aj[i].Transicao == "dissolver" {
				t = duracaoDissolver
			}
			t = math.Min(t, math.Min(durs[i]/2, cur/2))
			ts[i] = t
		}
		cur += durs[i] - ts[i]
	}
	return ts, cur, comMistura
}

// filtroEmendas monta o filter_complex que junta os segmentos com xfade (vídeo) e acrossfade (áudio).
func filtroEmendas(durs, ts []float64) string {
	var b strings.Builder
	cur := durs[0]
	vant, aant := "[0:v]", "[0:a]"
	for i := 1; i < len(durs); i++ {
		vn, an := fmt.Sprintf("[v%d]", i), fmt.Sprintf("[a%d]", i)
		fmt.Fprintf(&b, "%s[%d:v]xfade=transition=fade:duration=%.3f:offset=%.3f%s;", vant, i, ts[i], cur-ts[i], vn)
		fmt.Fprintf(&b, "%s[%d:a]acrossfade=d=%.3f:c1=tri:c2=tri%s;", aant, i, ts[i], an)
		cur += durs[i] - ts[i]
		vant, aant = vn, an
	}
	s := b.String()
	return strings.TrimSuffix(s, ";")
}
