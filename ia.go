package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// A conversa com os modelos de IA (Gemini, Claude, OpenAI e compatíveis, Ollama) é feita pelo programa
// em Rust da pasta conector-ia. O Go só guarda a configuração, chama o conector e repassa a resposta.
// As chaves de API ficam em data/ia.json e só o conector as lê: elas nunca voltam para a página.

var provedoresIA = map[string]struct{ nome, env string }{
	"gemini": {"Gemini", "GEMINI_API_KEY"},
	"claude": {"Claude", "ANTHROPIC_API_KEY"},
	"openai": {"OpenAI", "OPENAI_API_KEY"},
	"ollama": {"Ollama", ""},
}

type iaProv struct {
	Chave   string `json:"chave,omitempty"`
	Modelo  string `json:"modelo,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
}

type iaConfig struct {
	Ativo      string            `json:"ativo,omitempty"`
	Provedores map[string]iaProv `json:"provedores,omitempty"`
}

func (s *Server) iaConfigPath() string { return filepath.Join(s.dataDir, "ia.json") }

func (s *Server) leIAConfig() (iaConfig, error) {
	var c iaConfig
	b, err := os.ReadFile(s.iaConfigPath())
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(bytes.TrimSpace(b)) == 0) {
		return iaConfig{Provedores: map[string]iaProv{}}, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("data/ia.json inválido: %w", err)
	}
	if c.Provedores == nil {
		c.Provedores = map[string]iaProv{}
	}
	return c, nil
}

func (s *Server) gravaIAConfig(c iaConfig) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.iaConfigPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.iaConfigPath())
}

// conectorPath procura o conector: ESTUDIO_CONECTOR, ao lado do executável, na pasta do projeto ou no PATH.
func conectorPath() (string, error) {
	nome := "conector-ia"
	if runtime.GOOS == "windows" {
		nome += ".exe"
	}
	var cand []string
	if p := os.Getenv("ESTUDIO_CONECTOR"); p != "" {
		cand = append(cand, p)
	}
	if exe, err := os.Executable(); err == nil {
		cand = append(cand, filepath.Join(filepath.Dir(exe), nome), filepath.Join(filepath.Dir(exe), "conector-ia", "target", "release", nome))
	}
	cand = append(cand, filepath.Join("conector-ia", "target", "release", nome))
	for _, c := range cand {
		if fileExists(c) {
			return c, nil
		}
	}
	if p, err := exec.LookPath(nome); err == nil {
		return p, nil
	}
	return "", errors.New("o conector de IA não foi encontrado: rode `cargo build --release` na pasta conector-ia (veja o README)")
}

const (
	maxRespostaIA = 1 << 20
	tempoIA       = 130 * time.Second
)

// chamaConector manda o pedido ao programa em Rust e devolve a resposta já decodificada.
// Erros do próprio conector (chave ausente, provedor fora do ar...) voltam como erro com a mensagem dele.
func (s *Server) chamaConector(ctx context.Context, pedido map[string]any) (map[string]any, error) {
	exe, err := conectorPath()
	if err != nil {
		return nil, err
	}
	entrada, err := json.Marshal(pedido)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, tempoIA)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--config", s.iaConfigPath())
	cmd.Stdin = bytes.NewReader(entrada)
	var saida, errs bytes.Buffer
	cmd.Stdout = &limitado{w: &saida, max: maxRespostaIA}
	cmd.Stderr = &limitado{w: &errs, max: 4096}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("a IA demorou demais para responder")
		}
		if msg := strings.TrimSpace(errs.String()); msg != "" {
			return nil, fmt.Errorf("o conector de IA falhou: %s", msg)
		}
		return nil, fmt.Errorf("o conector de IA falhou: %w", err)
	}
	var resp map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(saida.Bytes()), &resp); err != nil {
		return nil, errors.New("o conector de IA devolveu uma resposta ilegível")
	}
	if ok, _ := resp["ok"].(bool); !ok {
		msg, _ := resp["erro"].(string)
		if msg == "" {
			msg = "a IA não conseguiu responder"
		}
		return nil, errors.New(msg)
	}
	return resp, nil
}

// limitado descarta o que passar de `max` bytes, para um conector defeituoso não encher a memória.
type limitado struct {
	w   io.Writer
	max int
	n   int
}

func (l *limitado) Write(p []byte) (int, error) {
	if falta := l.max - l.n; falta > 0 {
		if len(p) > falta {
			l.w.Write(p[:falta])
		} else {
			l.w.Write(p)
		}
	}
	l.n += len(p)
	return len(p), nil
}

func limitaTexto(s string, max int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

// ---- rotas ----

type iaProvView struct {
	Nome       string `json:"nome"`
	TemChave   bool   `json:"tem_chave"`
	Origem     string `json:"origem,omitempty"` // "arquivo" ou "ambiente"
	Modelo     string `json:"modelo"`
	BaseURL    string `json:"base_url"`
	ExigeChave bool   `json:"exige_chave"`
}

func (s *Server) iaStatus(w http.ResponseWriter, r *http.Request) {
	s.iaMu.Lock()
	c, err := s.leIAConfig()
	s.iaMu.Unlock()
	if err != nil {
		erroJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	provs := map[string]iaProvView{}
	for id, p := range provedoresIA {
		cfg := c.Provedores[id]
		v := iaProvView{Nome: p.nome, Modelo: cfg.Modelo, BaseURL: cfg.BaseURL, ExigeChave: id != "ollama"}
		switch {
		case strings.TrimSpace(cfg.Chave) != "":
			v.TemChave, v.Origem = true, "arquivo"
		case p.env != "" && strings.TrimSpace(os.Getenv(p.env)) != "":
			v.TemChave, v.Origem = true, "ambiente"
		}
		provs[id] = v
	}
	_, errC := conectorPath()
	escreveJSON(w, http.StatusOK, map[string]any{"ativo": c.Ativo, "provedores": provs, "conector": errC == nil})
}

type iaConfigReq struct {
	Provedor    string  `json:"provedor"`
	Ativo       *bool   `json:"ativo"` // true: este vira o provedor padrão
	Chave       *string `json:"chave"` // ausente ou vazia: mantém a atual
	ApagarChave bool    `json:"apagar_chave"`
	Modelo      *string `json:"modelo"`
	BaseURL     *string `json:"base_url"`
}

func campoIA(p *string, max int, nome string) (valor string, presente bool, err error) {
	if p == nil {
		return "", false, nil
	}
	v := strings.TrimSpace(*p)
	if utf8.RuneCountInString(v) > max || strings.ContainsAny(v, "\r\n") {
		return "", false, fmt.Errorf("%s inválido", nome)
	}
	return v, true, nil
}

func (s *Server) iaSalva(w http.ResponseWriter, r *http.Request) {
	var req iaConfigReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		erroJSON(w, http.StatusBadRequest, "pedido inválido")
		return
	}
	if _, ok := provedoresIA[req.Provedor]; !ok {
		erroJSON(w, http.StatusBadRequest, "provedor desconhecido (use gemini, claude, openai ou ollama)")
		return
	}
	chave, temChave, err1 := campoIA(req.Chave, 400, "chave")
	modelo, temModelo, err2 := campoIA(req.Modelo, 100, "modelo")
	base, temBase, err3 := campoIA(req.BaseURL, 300, "endereço")
	if err := errors.Join(err1, err2, err3); err != nil {
		erroJSON(w, http.StatusBadRequest, strings.ReplaceAll(err.Error(), "\n", "; "))
		return
	}
	if temBase && base != "" && !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		erroJSON(w, http.StatusBadRequest, "o endereço precisa começar com http:// ou https://")
		return
	}
	s.iaMu.Lock()
	defer s.iaMu.Unlock()
	c, err := s.leIAConfig()
	if err != nil {
		erroJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	p := c.Provedores[req.Provedor]
	if req.ApagarChave {
		p.Chave = ""
	} else if temChave && chave != "" {
		p.Chave = chave
	}
	if temModelo {
		p.Modelo = modelo
	}
	if temBase {
		p.BaseURL = base
	}
	c.Provedores[req.Provedor] = p
	if req.Ativo != nil && *req.Ativo {
		c.Ativo = req.Provedor
	}
	if err := s.gravaIAConfig(c); err != nil {
		erroJSON(w, http.StatusInternalServerError, "não consegui salvar a configuração de IA")
		return
	}
	escreveJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type iaPedidoReq struct {
	Provedor   string `json:"provedor"`
	Modelo     string `json:"modelo"`
	Ideia      string `json:"ideia"`
	NCenas     int    `json:"n_cenas"`
	Estilo     string `json:"estilo"`
	Prompt     string `json:"prompt"`
	Instrucao  string `json:"instrucao"`
	Plataforma string `json:"plataforma"`
}

// iaFazer é a base das rotas que falam com a IA: lê o pedido, valida, chama o conector (um por vez) e responde.
func (s *Server) iaFazer(acao string, extra func(*iaPedidoReq) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req iaPedidoReq
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			erroJSON(w, http.StatusBadRequest, "pedido inválido")
			return
		}
		if _, ok := provedoresIA[req.Provedor]; req.Provedor != "" && !ok {
			erroJSON(w, http.StatusBadRequest, "provedor desconhecido (use gemini, claude, openai ou ollama)")
			return
		}
		if extra != nil {
			if err := extra(&req); err != nil {
				erroJSON(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if !s.iaOcupado.TryLock() {
			erroJSON(w, http.StatusConflict, "já existe um pedido à IA em andamento")
			return
		}
		defer s.iaOcupado.Unlock()
		resp, err := s.chamaConector(r.Context(), map[string]any{
			"acao": acao, "provedor": req.Provedor, "modelo": limitaTexto(req.Modelo, 100),
			"ideia": limitaTexto(req.Ideia, 2000), "n_cenas": req.NCenas, "estilo": limitaTexto(req.Estilo, 1500),
			"prompt": limitaTexto(req.Prompt, 2000), "instrucao": limitaTexto(req.Instrucao, 500), "plataforma": req.Plataforma,
		})
		if err != nil {
			erroJSON(w, http.StatusBadGateway, err.Error())
			return
		}
		escreveJSON(w, http.StatusOK, resp)
	}
}

func (s *Server) iaRotas(m *http.ServeMux) {
	m.HandleFunc("GET /api/ia", s.iaStatus)
	m.HandleFunc("PUT /api/ia", s.iaSalva)
	m.HandleFunc("POST /api/ia/testar", s.iaFazer("testar", nil))
	m.HandleFunc("POST /api/ia/modelos", s.iaFazer("modelos", nil))
	m.HandleFunc("POST /api/ia/roteiro", s.iaFazer("roteiro", func(r *iaPedidoReq) error {
		if strings.TrimSpace(r.Ideia) == "" {
			return errors.New("descreva a ideia do vídeo")
		}
		if r.NCenas < 0 || r.NCenas > 12 {
			return errors.New("o número de cenas deve ficar entre 1 e 12")
		}
		return nil
	}))
	m.HandleFunc("POST /api/ia/publicar", s.iaFazer("publicar", func(r *iaPedidoReq) error {
		if r.Plataforma != "yt" && r.Plataforma != "tt" && r.Plataforma != "ig" {
			return errors.New("plataforma desconhecida (use yt, tt ou ig)")
		}
		if strings.TrimSpace(r.Ideia) == "" {
			return errors.New("o vídeo ainda não tem cenas para resumir")
		}
		return nil
	}))
	m.HandleFunc("POST /api/ia/melhorar", s.iaFazer("melhorar", func(r *iaPedidoReq) error {
		if strings.TrimSpace(r.Prompt) == "" {
			return errors.New("a cena ainda não tem prompt para melhorar")
		}
		return nil
	}))
}
