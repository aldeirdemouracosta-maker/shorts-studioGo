// shorts-studioGo: estúdio local para planejar, montar e postar vídeos curtos feitos com IA.
//
// Um único binário, só biblioteca padrão. Serve a interface (web/index.html), guarda o
// projeto e os clipes em disco, monta o vídeo final com o FFmpeg e envia ao YouTube.
package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"time"
)

//go:embed web
var webFS embed.FS

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "endereço de escuta (mantenha em 127.0.0.1)")
	data := flag.String("data", "data", "pasta com projeto, clipes, client_secret.json e token.json")
	abrir := flag.Bool("abrir", runtime.GOOS == "windows", "abre o navegador ao iniciar")
	flag.Parse()

	web, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatal(err)
	}
	srv, err := newServer(*data, *addr, web)
	if err != nil {
		log.Fatal(err)
	}

	httpSrv := &http.Server{Addr: *addr, Handler: srv.routes(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shCtx)
	}()

	url := "http://" + *addr
	fmt.Println("Estúdio de curtas em", url, "(Ctrl+C para sair)")
	if *abrir {
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	}
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
