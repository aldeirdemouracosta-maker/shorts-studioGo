package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Cada projeto mora em data/projetos/<id>/ com projeto.json, clipes/, musicas/ e curta.mp4.
// O projeto "aberto" é o que as rotas /api/projeto, /api/clipes, /api/musicas e /api/montar usam.

var reIDProjeto = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

func (s *Server) projDir(id string) string { return filepath.Join(s.dataDir, "projetos", id) }

// dir devolve a pasta do projeto aberto.
func (s *Server) dir() string {
	s.projMu.RLock()
	defer s.projMu.RUnlock()
	return s.projDir(s.atual)
}

func (s *Server) criaDirProjeto(id string) error {
	for _, sub := range []string{"clipes", "musicas"} {
		if err := os.MkdirAll(filepath.Join(s.projDir(id), sub), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) listaIDs() []string {
	ents, _ := os.ReadDir(filepath.Join(s.dataDir, "projetos"))
	var ids []string
	for _, e := range ents {
		if e.IsDir() && reIDProjeto.MatchString(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	sort.Strings(ids)
	return ids
}

func (s *Server) existeProjeto(id string) bool {
	if !reIDProjeto.MatchString(id) {
		return false
	}
	st, err := os.Stat(s.projDir(id))
	return err == nil && st.IsDir()
}

// iniciaProjetos escolhe o projeto aberto ao iniciar (o último usado, ou cria "padrao").
func (s *Server) iniciaProjetos() error {
	if err := os.MkdirAll(filepath.Join(s.dataDir, "projetos"), 0o755); err != nil {
		return err
	}
	b, _ := os.ReadFile(filepath.Join(s.dataDir, "atual.txt"))
	id := strings.TrimSpace(string(b))
	if !s.existeProjeto(id) {
		if ids := s.listaIDs(); len(ids) > 0 {
			id = ids[0]
		} else {
			id = "padrao"
			if err := s.criaDirProjeto(id); err != nil {
				return err
			}
		}
	}
	return s.selecionaProjeto(id)
}

func (s *Server) selecionaProjeto(id string) error {
	s.projMu.Lock()
	s.atual = id
	s.projMu.Unlock()
	return escreveAtomico(filepath.Join(s.dataDir, "atual.txt"), []byte(id), 0o644)
}

var tiraAcentos = strings.NewReplacer("á", "a", "à", "a", "â", "a", "ã", "a", "ä", "a", "é", "e", "ê", "e", "è", "e",
	"í", "i", "ì", "i", "ó", "o", "ô", "o", "õ", "o", "ò", "o", "ú", "u", "ù", "u", "ü", "u", "ç", "c")

func slug(nome string) string {
	nome = tiraAcentos.Replace(strings.ToLower(nome))
	var b strings.Builder
	traco := false
	for _, r := range nome {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			traco = false
		} else if !traco && b.Len() > 0 {
			b.WriteByte('-')
			traco = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 24 {
		out = strings.Trim(out[:24], "-")
	}
	if out == "" {
		out = "projeto"
	}
	return out
}

func novoID(nome string) string {
	buf := make([]byte, 3)
	_, _ = rand.Read(buf)
	return slug(nome) + "-" + hex.EncodeToString(buf)
}

type resumoProjeto struct {
	ID         string    `json:"id"`
	Nome       string    `json:"nome"`
	Atualizado time.Time `json:"atualizado"`
	Cenas      int       `json:"cenas"`
	Final      bool      `json:"final"`
	Atual      bool      `json:"atual"`
}

func (s *Server) resumo(id string) resumoProjeto {
	r := resumoProjeto{ID: id, Nome: id}
	p := filepath.Join(s.projDir(id), "projeto.json")
	if st, err := os.Stat(p); err == nil {
		r.Atualizado = st.ModTime()
	} else if st, err := os.Stat(s.projDir(id)); err == nil {
		r.Atualizado = st.ModTime()
	}
	if b, err := os.ReadFile(p); err == nil {
		var v struct {
			Nome  string            `json:"nome"`
			Cenas []json.RawMessage `json:"cenas"`
		}
		if json.Unmarshal(b, &v) == nil {
			if strings.TrimSpace(v.Nome) != "" {
				r.Nome = v.Nome
			}
			r.Cenas = len(v.Cenas)
		}
	}
	r.Final = fileExists(filepath.Join(s.projDir(id), "curta.mp4"))
	s.projMu.RLock()
	r.Atual = id == s.atual
	s.projMu.RUnlock()
	return r
}

func (s *Server) listaProjetos(w http.ResponseWriter, r *http.Request) {
	out := []resumoProjeto{}
	for _, id := range s.listaIDs() {
		out = append(out, s.resumo(id))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Atualizado.After(out[j].Atualizado) })
	escreveJSON(w, http.StatusOK, map[string]any{"projetos": out})
}

type nomeReq struct {
	Nome string `json:"nome"`
}

func leNome(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req nomeReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		erroJSON(w, http.StatusBadRequest, "pedido inválido")
		return "", false
	}
	n := limpa(req.Nome)
	if n == "" || len([]rune(n)) > 80 {
		erroJSON(w, http.StatusBadRequest, "o nome precisa ter de 1 a 80 caracteres")
		return "", false
	}
	return n, true
}

// criaProjeto cria um projeto vazio e o abre. O cliente salva o conteúdo logo depois, com PUT.
func (s *Server) criaProjeto(w http.ResponseWriter, r *http.Request) {
	nome, ok := leNome(w, r)
	if !ok {
		return
	}
	id := novoID(nome)
	if err := s.criaDirProjeto(id); err != nil {
		erroJSON(w, http.StatusInternalServerError, "não consegui criar o projeto")
		return
	}
	if err := s.gravaNome(id, nome); err != nil {
		erroJSON(w, http.StatusInternalServerError, "não consegui criar o projeto")
		return
	}
	if err := s.selecionaProjeto(id); err != nil {
		erroJSON(w, http.StatusInternalServerError, "não consegui abrir o projeto")
		return
	}
	escreveJSON(w, http.StatusOK, map[string]string{"id": id})
}

// gravaNome troca só o campo "nome" do projeto.json, preservando o resto.
func (s *Server) gravaNome(id, nome string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := filepath.Join(s.projDir(id), "projeto.json")
	obj := map[string]json.RawMessage{}
	if b, err := os.ReadFile(p); err == nil {
		if json.Unmarshal(b, &obj) != nil {
			obj = map[string]json.RawMessage{}
		}
	}
	nb, _ := json.Marshal(nome)
	obj["nome"] = nb
	b, _ := json.Marshal(obj)
	return escreveAtomico(p, b, 0o644)
}

func (s *Server) abreProjeto(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.existeProjeto(id) {
		erroJSON(w, http.StatusNotFound, "projeto não encontrado")
		return
	}
	if err := s.selecionaProjeto(id); err != nil {
		erroJSON(w, http.StatusInternalServerError, "não consegui abrir o projeto")
		return
	}
	escreveJSON(w, http.StatusOK, map[string]string{"id": id})
}

func (s *Server) renomeiaProjeto(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.existeProjeto(id) {
		erroJSON(w, http.StatusNotFound, "projeto não encontrado")
		return
	}
	nome, ok := leNome(w, r)
	if !ok {
		return
	}
	if err := s.gravaNome(id, nome); err != nil {
		erroJSON(w, http.StatusInternalServerError, "não consegui renomear")
		return
	}
	escreveJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) apagaProjeto(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.existeProjeto(id) {
		erroJSON(w, http.StatusNotFound, "projeto não encontrado")
		return
	}
	if err := os.RemoveAll(s.projDir(id)); err != nil {
		erroJSON(w, http.StatusInternalServerError, "não consegui apagar")
		return
	}
	s.projMu.RLock()
	eraAtual := id == s.atual
	s.projMu.RUnlock()
	if eraAtual {
		if err := s.iniciaProjetos(); err != nil {
			erroJSON(w, http.StatusInternalServerError, "projeto apagado, mas não consegui abrir outro")
			return
		}
	}
	escreveJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func copiaArquivo(origem, destino string) error {
	in, err := os.Open(origem)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(destino)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

