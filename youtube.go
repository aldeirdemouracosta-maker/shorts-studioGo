package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const ytScope = "https://www.googleapis.com/auth/youtube.upload"

// Variável para os testes apontarem para um servidor falso.
var ytUploadURL = "https://www.googleapis.com/upload/youtube/v3/videos"

type clientSecret struct {
	Installed struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		AuthURI      string `json:"auth_uri"`
		TokenURI     string `json:"token_uri"`
	} `json:"installed"`
}

type token struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	Expiry       time.Time `json:"expiry"`
}

func (s *Server) secretPath() string { return filepath.Join(s.dataDir, "client_secret.json") }
func (s *Server) tokenPath() string  { return filepath.Join(s.dataDir, "token.json") }

func (s *Server) carregaSecret() (*clientSecret, error) {
	b, err := os.ReadFile(s.secretPath())
	if err != nil {
		return nil, errors.New("falta data/client_secret.json (veja o README)")
	}
	var c clientSecret
	if json.Unmarshal(b, &c) != nil || c.Installed.ClientID == "" || c.Installed.TokenURI == "" {
		return nil, errors.New("client_secret.json inválido: use o tipo 'App para computador'")
	}
	return &c, nil
}

func (s *Server) carregaToken() (*token, error) {
	b, err := os.ReadFile(s.tokenPath())
	if err != nil {
		return nil, err
	}
	var t token
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Server) salvaToken(t *token) error {
	b, _ := json.MarshalIndent(t, "", "  ")
	return escreveAtomico(s.tokenPath(), b, 0o600)
}

func (s *Server) ytStatus(w http.ResponseWriter, r *http.Request) {
	_, errSecret := s.carregaSecret()
	s.mu.Lock()
	t, errTok := s.carregaToken()
	s.mu.Unlock()
	escreveJSON(w, http.StatusOK, map[string]bool{
		"configurado":  errSecret == nil,
		"autenticado":  errSecret == nil && errTok == nil && t.RefreshToken != "",
		"video_pronto": fileExists(s.finalPath()),
	})
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func (s *Server) redirectURI(r *http.Request) string { return "http://" + r.Host + "/oauth/callback" }

func (s *Server) ytAuth(w http.ResponseWriter, r *http.Request) {
	c, err := s.carregaSecret()
	if err != nil {
		erroJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	state := hex.EncodeToString(buf)
	s.oauthLock.Lock()
	s.oauthWant = state
	s.oauthLock.Unlock()

	authURI := c.Installed.AuthURI
	if authURI == "" {
		authURI = "https://accounts.google.com/o/oauth2/v2/auth"
	}
	q := url.Values{
		"client_id":     {c.Installed.ClientID},
		"redirect_uri":  {s.redirectURI(r)},
		"response_type": {"code"},
		"scope":         {ytScope},
		"access_type":   {"offline"},
		"prompt":        {"consent"},
		"state":         {state},
	}
	http.Redirect(w, r, authURI+"?"+q.Encode(), http.StatusFound)
}

func (s *Server) ytCallback(w http.ResponseWriter, r *http.Request) {
	s.oauthLock.Lock()
	want := s.oauthWant
	s.oauthWant = ""
	s.oauthLock.Unlock()
	if want == "" || r.URL.Query().Get("state") != want {
		http.Error(w, "estado inválido; volte ao estúdio e tente conectar de novo", http.StatusBadRequest)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		http.Error(w, "o Google recusou a autorização: "+e, http.StatusBadRequest)
		return
	}
	c, err := s.carregaSecret()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	t, err := s.trocaToken(r.Context(), c, url.Values{
		"code":         {r.URL.Query().Get("code")},
		"redirect_uri": {s.redirectURI(r)},
		"grant_type":   {"authorization_code"},
	})
	if err != nil {
		http.Error(w, "falha ao obter o token: "+err.Error(), http.StatusBadGateway)
		return
	}
	s.mu.Lock()
	err = s.salvaToken(t)
	s.mu.Unlock()
	if err != nil {
		http.Error(w, "falha ao salvar o token", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/#publicar", http.StatusFound)
}

// trocaToken chama o endpoint de token do Google (código ou refresh).
func (s *Server) trocaToken(ctx context.Context, c *clientSecret, form url.Values) (*token, error) {
	form.Set("client_id", c.Installed.ClientID)
	form.Set("client_secret", c.Installed.ClientSecret)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.Installed.TokenURI, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var tr struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Error        string `json:"error"`
		ErrorDesc    string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &tr)
	if resp.StatusCode != http.StatusOK || tr.AccessToken == "" {
		return nil, fmt.Errorf("%s %s", tr.Error, tr.ErrorDesc)
	}
	return &token{AccessToken: tr.AccessToken, RefreshToken: tr.RefreshToken,
		Expiry: time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)}, nil
}

// tokenValido devolve um access token, renovando-o se estiver perto de vencer.
func (s *Server) tokenValido(ctx context.Context) (string, error) {
	c, err := s.carregaSecret()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.carregaToken()
	if err != nil || t.RefreshToken == "" {
		return "", errors.New("conta do Google não conectada")
	}
	if time.Until(t.Expiry) > time.Minute {
		return t.AccessToken, nil
	}
	novo, err := s.trocaToken(ctx, c, url.Values{"refresh_token": {t.RefreshToken}, "grant_type": {"refresh_token"}})
	if err != nil {
		return "", fmt.Errorf("falha ao renovar o acesso: %w", err)
	}
	novo.RefreshToken = t.RefreshToken
	if err := s.salvaToken(novo); err != nil {
		return "", err
	}
	return novo.AccessToken, nil
}

// ---- envio ----

type enviarReq struct {
	Titulo     string `json:"titulo"`
	Texto      string `json:"texto"`
	Quando     string `json:"quando"` // "2006-01-02T15:04", hora local; vazio = só privado
	ConteudoIA bool   `json:"conteudo_ia"`
	DryRun     bool   `json:"dry_run"`
}

// corpoYouTube monta o JSON da API. O vídeo sempre começa privado; com `quando`, a API o publica na data.
func corpoYouTube(req enviarReq, agora time.Time, loc *time.Location) (map[string]any, error) {
	titulo := limpa(req.Titulo)
	if titulo == "" {
		return nil, errors.New("falta o título")
	}
	if !req.ConteudoIA {
		return nil, errors.New("declare o vídeo como conteúdo gerado por IA")
	}
	if r := []rune(titulo); len(r) > 100 {
		titulo = string(r[:100])
	}
	texto := limpa(req.Texto)
	if !strings.Contains(strings.ToLower(texto), "#shorts") {
		texto = limpa(texto + "\n\n#shorts")
	}
	if r := []rune(texto); len(r) > 5000 {
		texto = string(r[:5000])
	}
	status := map[string]any{
		"privacyStatus":           "private",
		"selfDeclaredMadeForKids": false,
		"containsSyntheticMedia":  true,
	}
	if q := limpa(req.Quando); q != "" {
		t, err := time.ParseInLocation("2006-01-02T15:04", q, loc)
		if err != nil {
			return nil, errors.New("data de agendamento inválida")
		}
		if !t.After(agora.Add(5 * time.Minute)) {
			return nil, errors.New("a data de agendamento precisa estar pelo menos 5 minutos no futuro")
		}
		status["publishAt"] = t.UTC().Format("2006-01-02T15:04:05Z")
	}
	return map[string]any{
		"snippet": map[string]any{"title": titulo, "description": texto, "categoryId": "22"},
		"status":  status,
	}, nil
}

func (s *Server) ytEnviar(w http.ResponseWriter, r *http.Request) {
	var req enviarReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<18)).Decode(&req); err != nil {
		erroJSON(w, http.StatusBadRequest, "pedido inválido")
		return
	}
	corpo, err := corpoYouTube(req, time.Now(), time.Local)
	if err != nil {
		erroJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := os.Stat(s.finalPath())
	if err != nil {
		erroJSON(w, http.StatusBadRequest, "monte o vídeo final (etapa 2) antes de enviar")
		return
	}
	if req.DryRun {
		escreveJSON(w, http.StatusOK, map[string]any{"simulacao": true, "video": "curta.mp4",
			"tamanho_mb": float64(info.Size()) / 1e6, "corpo": corpo})
		return
	}
	tok, err := s.tokenValido(r.Context())
	if err != nil {
		erroJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	id, err := enviarVideo(r.Context(), tok, s.finalPath(), corpo)
	if err != nil {
		erroJSON(w, http.StatusBadGateway, err.Error())
		return
	}
	escreveJSON(w, http.StatusOK, map[string]string{"id": id, "url": "https://youtu.be/" + id})
}

// enviarVideo usa o upload retomável da API: abre a sessão com os metadados e envia o arquivo.
func enviarVideo(ctx context.Context, accessToken, arquivo string, corpo map[string]any) (string, error) {
	meta, _ := json.Marshal(corpo)
	f, err := os.Open(arquivo)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, _ := f.Stat()

	abre, _ := http.NewRequestWithContext(ctx, http.MethodPost, ytUploadURL+"?uploadType=resumable&part=snippet,status", bytes.NewReader(meta))
	abre.Header.Set("Authorization", "Bearer "+accessToken)
	abre.Header.Set("Content-Type", "application/json; charset=UTF-8")
	abre.Header.Set("X-Upload-Content-Type", "video/mp4")
	abre.Header.Set("X-Upload-Content-Length", fmt.Sprint(info.Size()))
	resp, err := http.DefaultClient.Do(abre)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return "", fmt.Errorf("o YouTube recusou o pedido (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", errors.New("o YouTube não devolveu o endereço de envio")
	}

	put, _ := http.NewRequestWithContext(ctx, http.MethodPut, loc, f)
	put.ContentLength = info.Size()
	put.Header.Set("Content-Type", "video/mp4")
	up, err := http.DefaultClient.Do(put)
	if err != nil {
		return "", err
	}
	defer up.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(up.Body, 1<<20))
	if up.StatusCode != http.StatusOK && up.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("falha no envio (%d): %s", up.StatusCode, strings.TrimSpace(string(b)))
	}
	var v struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(b, &v) != nil || v.ID == "" {
		return "", errors.New("resposta do YouTube sem id do vídeo")
	}
	return v.ID, nil
}
