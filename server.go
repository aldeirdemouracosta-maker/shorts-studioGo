package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	maxProjeto = 2 << 20   // 2 MiB
	maxClipe   = 300 << 20 // 300 MiB
)

var reNomeClipe = regexp.MustCompile(`^tomada([1-9][0-9]?)\.mp4$`)

// Server guarda o estado local do estúdio.
type Server struct {
	dataDir string
	host    string // host:porta em que o servidor escuta
	web     fs.FS

	mu        sync.Mutex // protege projeto.json e token.json
	montando  sync.Mutex // uma montagem por vez
	oauthLock sync.Mutex
	projMu    sync.RWMutex
	iaMu      sync.Mutex // protege data/ia.json
	iaOcupado sync.Mutex // um pedido à IA por vez
	atual     string     // id do projeto aberto
	oauthWant string     // "state" esperado no retorno do Google
}

func newServer(dataDir, host string, web fs.FS) (*Server, error) {
	s := &Server{dataDir: dataDir, host: host, web: web}
	if err := s.iniciaProjetos(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/projetos", s.listaProjetos)
	m.HandleFunc("POST /api/projetos", s.criaProjeto)
	m.HandleFunc("POST /api/projetos/mesclar", s.mesclaProjetos)
	m.HandleFunc("POST /api/projetos/{id}/abrir", s.abreProjeto)
	m.HandleFunc("PUT /api/projetos/{id}/nome", s.renomeiaProjeto)
	m.HandleFunc("POST /api/projetos/{id}/duplicar", s.duplicaProjeto)
	m.HandleFunc("DELETE /api/projetos/{id}", s.apagaProjeto)
	m.HandleFunc("GET /api/projeto", s.getProjeto)
	m.HandleFunc("PUT /api/projeto", s.putProjeto)
	m.HandleFunc("GET /api/clipes", s.listaClipes)
	m.HandleFunc("POST /api/clipes/ordem", s.ordenaClipes)
	m.HandleFunc("DELETE /api/clipes/{n}", s.apagaClipe)
	m.HandleFunc("POST /api/clipes/{n}", s.enviaClipe)
	m.HandleFunc("GET /clipes/{nome}", s.servirClipe)
	m.HandleFunc("GET /api/musicas", s.listaMusicas)
	m.HandleFunc("POST /api/musicas/{n}", s.enviaMusica)
	m.HandleFunc("DELETE /api/musicas/{n}", s.apagaMusica)
	m.HandleFunc("GET /musicas/{n}", s.servirMusica)
	m.HandleFunc("POST /api/montar", s.montar)
	m.HandleFunc("GET /curta.mp4", s.servirFinal)
	m.HandleFunc("GET /api/youtube/status", s.ytStatus)
	m.HandleFunc("GET /api/youtube/auth", s.ytAuth)
	m.HandleFunc("GET /oauth/callback", s.ytCallback)
	m.HandleFunc("POST /api/youtube/enviar", s.ytEnviar)
	s.iaRotas(m)
	estatico := http.FileServerFS(s.web)
	m.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache") // sempre confere se a página mudou depois de uma atualização
		estatico.ServeHTTP(w, r)
	})
	return s.guard(m)
}

// guard protege a API local contra páginas de outros sites (CSRF e DNS rebinding):
// o Host precisa ser o nosso e, em pedidos que alteram algo, a origem também.
func (s *Server) guard(next http.Handler) http.Handler {
	_, port, _ := net.SplitHostPort(s.host)
	ok := map[string]bool{s.host: true, "localhost:" + port: true, "127.0.0.1:" + port: true}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok[r.Host] {
			erroJSON(w, http.StatusForbidden, "host não permitido")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
				erroJSON(w, http.StatusForbidden, "origem não permitida")
				return
			}
			if sf := r.Header.Get("Sec-Fetch-Site"); sf != "" && sf != "same-origin" && sf != "none" {
				erroJSON(w, http.StatusForbidden, "origem não permitida")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func escreveJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func erroJSON(w http.ResponseWriter, status int, msg string) {
	escreveJSON(w, status, map[string]string{"erro": msg})
}

// ---- projeto ----

func (s *Server) projetoPath() string { return filepath.Join(s.dir(), "projeto.json") }

func (s *Server) getProjeto(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	b, err := os.ReadFile(s.projetoPath())
	s.mu.Unlock()
	if os.IsNotExist(err) {
		b = []byte("{}")
	} else if err != nil {
		erroJSON(w, http.StatusInternalServerError, "não consegui ler o projeto")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

func (s *Server) putProjeto(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxProjeto))
	if err != nil {
		erroJSON(w, http.StatusRequestEntityTooLarge, "projeto grande demais")
		return
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(b, &obj) != nil {
		erroJSON(w, http.StatusBadRequest, "o projeto precisa ser um objeto JSON")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := escreveAtomico(s.projetoPath(), b, 0o644); err != nil {
		erroJSON(w, http.StatusInternalServerError, "não consegui salvar o projeto")
		return
	}
	escreveJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func escreveAtomico(path string, b []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---- clipes ----

func (s *Server) clipePath(n int) string {
	return filepath.Join(s.dir(), "clipes", fmt.Sprintf("tomada%d.mp4", n))
}

func (s *Server) finalPath() string { return filepath.Join(s.dir(), "curta.mp4") }

func (s *Server) listaClipes(w http.ResponseWriter, r *http.Request) {
	ns := []int{}
	ents, _ := os.ReadDir(filepath.Join(s.dir(), "clipes"))
	for _, e := range ents {
		if m := reNomeClipe.FindStringSubmatch(e.Name()); m != nil {
			n, _ := strconv.Atoi(m[1])
			ns = append(ns, n)
		}
	}
	sort.Ints(ns)
	_, err := os.Stat(s.finalPath())
	escreveJSON(w, http.StatusOK, map[string]any{"clipes": ns, "final": err == nil})
}

// pareceVideo confere o cabeçalho: MP4/MOV ("ftyp") ou WebM/Matroska (EBML).
func pareceVideo(h []byte) bool {
	if len(h) >= 12 && string(h[4:8]) == "ftyp" {
		return true
	}
	return len(h) >= 4 && h[0] == 0x1A && h[1] == 0x45 && h[2] == 0xDF && h[3] == 0xA3
}

func (s *Server) enviaClipe(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 || n > 99 {
		erroJSON(w, http.StatusBadRequest, "número de cena inválido (1 a 99)")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxClipe)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		erroJSON(w, http.StatusBadRequest, "envio inválido ou maior que 300 MB")
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, _, err := r.FormFile("clipe")
	if err != nil {
		erroJSON(w, http.StatusBadRequest, "faltou o campo 'clipe'")
		return
	}
	defer f.Close()

	head := make([]byte, 12)
	k, _ := io.ReadFull(f, head)
	if !pareceVideo(head[:k]) {
		erroJSON(w, http.StatusBadRequest, "o arquivo não parece um vídeo (use MP4, MOV ou WebM)")
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		erroJSON(w, http.StatusInternalServerError, "falha ao ler o arquivo")
		return
	}
	dst := s.clipePath(n)
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		erroJSON(w, http.StatusInternalServerError, "falha ao salvar o clipe")
		return
	}
	if _, err := io.Copy(out, f); err != nil {
		out.Close()
		os.Remove(tmp)
		erroJSON(w, http.StatusInternalServerError, "falha ao salvar o clipe")
		return
	}
	out.Close()
	if err := os.Rename(tmp, dst); err != nil {
		erroJSON(w, http.StatusInternalServerError, "falha ao salvar o clipe")
		return
	}
	escreveJSON(w, http.StatusOK, map[string]any{"ok": true, "cena": n})
}

// ordenaClipes reordena as cenas: ordem[i] é o número (1 a N) da cena que passa
// a ocupar a posição i+1. Só os arquivos dos clipes mudam de nome; o texto das
// cenas é gravado pela página em PUT /api/projeto.
func (s *Server) ordenaClipes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ordem []int `json:"ordem"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		erroJSON(w, http.StatusBadRequest, "pedido inválido")
		return
	}
	n := len(req.Ordem)
	if n < 1 || n > 99 {
		erroJSON(w, http.StatusBadRequest, "a ordem precisa ter de 1 a 99 cenas")
		return
	}
	vistos := make(map[int]bool, n)
	for _, v := range req.Ordem {
		if v < 1 || v > n || vistos[v] {
			erroJSON(w, http.StatusBadRequest, "a ordem precisa ser uma permutação de 1 a N")
			return
		}
		vistos[v] = true
	}
	if !s.montando.TryLock() {
		erroJSON(w, http.StatusConflict, "há uma montagem em andamento; espere terminar")
		return
	}
	defer s.montando.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	// fase 1: tira os clipes do caminho com nomes temporários; fase 2: põe nos novos números
	type mov struct{ tmp, dst string }
	var movs []mov
	for i, antigo := range req.Ordem {
		src := s.clipePath(antigo)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		tmp := src + ".mv"
		if err := os.Rename(src, tmp); err != nil {
			erroJSON(w, http.StatusInternalServerError, "falha ao reordenar os clipes")
			return
		}
		movs = append(movs, mov{tmp, s.clipePath(i + 1)})
	}
	for _, m := range movs {
		if err := os.Rename(m.tmp, m.dst); err != nil {
			erroJSON(w, http.StatusInternalServerError, "falha ao reordenar os clipes")
			return
		}
	}
	escreveJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apagaClipe(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 || n > 99 {
		erroJSON(w, http.StatusBadRequest, "número de cena inválido (1 a 99)")
		return
	}
	if !s.montando.TryLock() {
		erroJSON(w, http.StatusConflict, "há uma montagem em andamento; espere terminar")
		return
	}
	defer s.montando.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.clipePath(n)); err != nil && !os.IsNotExist(err) {
		erroJSON(w, http.StatusInternalServerError, "falha ao remover o clipe")
		return
	}
	escreveJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) servirClipe(w http.ResponseWriter, r *http.Request) {
	m := reNomeClipe.FindStringSubmatch(r.PathValue("nome"))
	if m == nil {
		http.NotFound(w, r)
		return
	}
	n, _ := strconv.Atoi(m[1])
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, s.clipePath(n))
}

func (s *Server) servirFinal(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, s.finalPath())
}

// ---- montagem ----

type montarReq struct {
	Cenas          []int    `json:"cenas"`
	Segundos       int      `json:"segundos"`
	Musicas        []Musica `json:"musicas"`
	VolumeOriginal *int     `json:"volume_original"`
	Ajustes        []Ajuste `json:"ajustes"`
}

// ---- músicas de fundo ----

const maxMusica = 100 << 20 // 100 MiB

// pareceAudio confere o cabeçalho: MP3 (ID3 ou quadro MPEG), WAV, OGG, FLAC, M4A/MP4 ou WebM.
func pareceAudio(h []byte) bool {
	switch {
	case len(h) >= 3 && string(h[:3]) == "ID3":
		return true
	case len(h) >= 2 && h[0] == 0xFF && h[1]&0xE0 == 0xE0:
		return true
	case len(h) >= 12 && string(h[:4]) == "RIFF" && string(h[8:12]) == "WAVE":
		return true
	case len(h) >= 4 && (string(h[:4]) == "OggS" || string(h[:4]) == "fLaC"):
		return true
	}
	return pareceVideo(h) // m4a e webm usam os mesmos contêineres
}

func numeroMusica(r *http.Request) (int, bool) {
	n, err := strconv.Atoi(r.PathValue("n"))
	return n, err == nil && n >= 1 && n <= 99
}

func (s *Server) listaMusicas(w http.ResponseWriter, r *http.Request) {
	ns := []int{}
	for n := 1; n <= 99; n++ {
		if fileExists(musicaPath(s.dir(), n)) {
			ns = append(ns, n)
		}
	}
	escreveJSON(w, http.StatusOK, map[string]any{"musicas": ns})
}

func (s *Server) enviaMusica(w http.ResponseWriter, r *http.Request) {
	n, ok := numeroMusica(r)
	if !ok {
		erroJSON(w, http.StatusBadRequest, "número de música inválido (1 a 99)")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMusica)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		erroJSON(w, http.StatusBadRequest, "envio inválido ou maior que 100 MB")
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, _, err := r.FormFile("musica")
	if err != nil {
		erroJSON(w, http.StatusBadRequest, "faltou o campo 'musica'")
		return
	}
	defer f.Close()
	head := make([]byte, 12)
	k, _ := io.ReadFull(f, head)
	if !pareceAudio(head[:k]) {
		erroJSON(w, http.StatusBadRequest, "o arquivo não parece áudio (use MP3, WAV, OGG, FLAC ou M4A)")
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		erroJSON(w, http.StatusInternalServerError, "falha ao ler o arquivo")
		return
	}
	dst := musicaPath(s.dir(), n)
	out, err := os.Create(dst + ".tmp")
	if err != nil {
		erroJSON(w, http.StatusInternalServerError, "falha ao salvar a música")
		return
	}
	_, err = io.Copy(out, f)
	out.Close()
	if err == nil {
		err = os.Rename(dst+".tmp", dst)
	}
	if err != nil {
		os.Remove(dst + ".tmp")
		erroJSON(w, http.StatusInternalServerError, "falha ao salvar a música")
		return
	}
	escreveJSON(w, http.StatusOK, map[string]any{"ok": true, "musica": n})
}

func (s *Server) apagaMusica(w http.ResponseWriter, r *http.Request) {
	n, ok := numeroMusica(r)
	if !ok {
		erroJSON(w, http.StatusBadRequest, "número de música inválido (1 a 99)")
		return
	}
	if err := os.Remove(musicaPath(s.dir(), n)); err != nil && !os.IsNotExist(err) {
		erroJSON(w, http.StatusInternalServerError, "falha ao apagar a música")
		return
	}
	escreveJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) servirMusica(w http.ResponseWriter, r *http.Request) {
	n, ok := numeroMusica(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, musicaPath(s.dir(), n))
}

func (s *Server) montar(w http.ResponseWriter, r *http.Request) {
	var req montarReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		erroJSON(w, http.StatusBadRequest, "pedido inválido")
		return
	}
	if req.Segundos == 0 {
		req.Segundos = 4
	}
	if !s.montando.TryLock() {
		erroJSON(w, http.StatusConflict, "já existe uma montagem em andamento")
		return
	}
	defer s.montando.Unlock()
	mix := Mix{Musicas: req.Musicas, VolOriginal: req.VolumeOriginal}
	if err := Montar(r.Context(), s.dir(), req.Cenas, req.Segundos, 1080, 1920, mix, req.Ajustes...); err != nil {
		erroJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	escreveJSON(w, http.StatusOK, map[string]any{"ok": true, "arquivo": "curta.mp4"})
}

func limpa(s string) string { return strings.TrimSpace(s) }
