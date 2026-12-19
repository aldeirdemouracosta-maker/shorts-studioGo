# shorts-studioGo

Estúdio local para planejar, montar e postar vídeos curtos (Shorts, Reels, TikTok) feitos com IA.

Você escreve o roteiro em cenas, copia o prompt de cada cena para o gerador de vídeo que preferir, anexa os clipes, monta o vídeo final e envia ao YouTube. O estúdio **não gera vídeo**: a geração continua no Gemini/Veo, Kling, Runway etc.

![Publicar](docs/publicar.jpg)

## Duas versões, a mesma interface

| | Versão HTML | Versão Go |
|---|---|---|
| Como usar | Abra `web/index.html` no navegador | `go run .` ou `shorts-studio.exe` |
| Roteiro, prompts, checklist | Sim (salvo no navegador) | Sim (salvo em `data/projetos/<id>/projeto.json`) |
| Histórico, renomear, duplicar, excluir | Sim | Sim |
| Mesclar projetos | Só as cenas | Cenas, clipes e vídeos finais |
| Anexar e prever clipes | Sim, só até fechar a página | Sim, salvos em `data/projetos/<id>/clipes/` |
| Reordenar cenas (arrastar ou setas) | Sim | Sim, e os clipes acompanham |
| Rolo de filme (apagar e incluir quadros, exportar capa) | Sim | Sim |
| Músicas de fundo (várias) | Prévia com música e comando do FFmpeg | Prévia e mistura sozinho |
| Montar `curta.mp4` | Só copia o script do FFmpeg | Monta sozinho (precisa de FFmpeg) |
| Postar no YouTube | Não | Sim, com agendamento |

A página detecta sozinha se há o servidor Go por trás e liga os recursos extras.

## Versão Go

Requisitos: Go 1.22+, FFmpeg e ffprobe no PATH. Só usa a biblioteca padrão.

```powershell
go run .
```

Abre em `http://127.0.0.1:8080`. Opções: `-addr`, `-data` (pasta de dados) e `-abrir=false`.

O servidor escuta só em `127.0.0.1` e recusa pedidos de outros sites (verifica Host e Origin).

### Montar o vídeo

Na etapa 2, **Montar vídeo final** iguala cada clipe a 1080×1920 a 24 fps, corta em 4 s, coloca áudio silencioso nos clipes sem som e junta tudo em `curta.mp4` dentro da pasta do projeto.

**Música de fundo:** até 10 faixas, cada uma com início, volume e repetição, mais o volume do áudio original. Entram na mesma montagem, com fade e limitador.

**Histórico e mesclagem:** os botões *Histórico* e *Ajuda* ficam no topo. Ao mesclar, as músicas de fundo não são copiadas, e os vídeos finais só são juntados se todos os projetos escolhidos tiverem um.

**Rolo de filme:** *Ver quadros* mostra os quadros dos clipes numa faixa pequena. Dá para apagar quadros e incluir imagens de uma pasta. A mudança vale para o rolo, não altera os clipes nem a montagem. **Exportar capa** baixa o quadro selecionado como JPG em resolução cheia e o grava como capa da cena (uma versão menor fica no projeto).

**Cenas:** o plano e a ação são editáveis, dá para remover o clipe, excluir a cena e reordenar (arrastando com o mouse, pela alça ⠿ com o dedo, ou com as setas). **Desfazer** (botão ou Ctrl+Z) volta a última edição, inclusive reordenar e excluir cena; um clipe apagado não volta.

**Ajustes do clipe**, por cena: início (corte do começo), duração (padrão: até 4 s ou o que o clipe tiver, no máximo 30 s), transição (corte seco, fade pelo preto ou dissolver de 0,5 s com a cena anterior) e texto na tela (até 100 caracteres, com acentos). A montagem usa a duração real de cada trecho; áudio e vídeo terminam juntos.

O texto na tela precisa de uma fonte TrueType: o app procura Arial, DejaVu ou Liberation no sistema. Se não achar, defina `ESTUDIO_FONTE` com o caminho de um arquivo `.ttf`.

### Sem servidor: script do YouTube

A versão HTML pode copiar um JSON que o script `scripts/postar_youtube.py` (Python, API do YouTube) usa para enviar o vídeo. Ele tem o mesmo requisito de credenciais da versão Go.

### Postar no YouTube

1. No Google Cloud, crie um projeto e ative a **YouTube Data API v3**.
2. Configure a tela de consentimento OAuth como **Externo** e adicione o seu e-mail como usuário de teste.
3. Crie um **ID do cliente OAuth** do tipo **App para computador** e salve o JSON como `data/client_secret.json`.
4. Na etapa 3, clique em **Conectar conta do Google**, depois em **Simular envio** para conferir o pedido, e em **Enviar ao YouTube** (pede uma segunda confirmação).

`client_secret.json` e `token.json` ficam em `data/`, que o Git ignora. Não os compartilhe.

Regras que o envio segue:
- O vídeo sempre sobe **privado**. Com data de agendamento, a API o publica na hora marcada.
- Declara conteúdo gerado por IA (`containsSyntheticMedia`). Sem a caixa marcada, o envio é recusado.
- Acrescenta `#shorts` à descrição se faltar.

Limites do YouTube a confirmar na documentação atual: projetos novos da API costumam ficar travados em privado até uma auditoria, e a cota gratuita comporta poucos envios por dia.

### TikTok e Instagram

Não implementados. Os dois exigem aprovação do app pelas plataformas. Por enquanto a página só prepara título, legenda e checklist.

## IA: conector em Rust

A conversa com os modelos de IA é feita por um programa em Rust, a pasta [`conector-ia`](conector-ia). O servidor Go só guarda a configuração e chama o conector; as chaves de API não passam pelo Go nem voltam para a página.

Provedores: **Gemini** (Google AI Studio, tem plano grátis), **Claude**, **OpenAI** e qualquer serviço compatível (Groq, OpenRouter, LM Studio: troque o endereço) e **Ollama** (modelo local, sem chave).

```powershell
cd conector-ia
cargo build --release
```

Na aba *Publicar*, **Sugerir com IA** escreve título e legenda de cada plataforma a partir das cenas (a caixa "Revisei legenda" volta a ficar desmarcada). Na aba *Roteiro*, abra **Gerar com IA**, escolha o provedor, cole a chave em *Conexão* e use **Salvar e testar**. Depois: descreva a ideia e **Gerar roteiro**, ou use **Melhorar com IA** em uma cena. O resultado entra no projeto e pode ser desfeito com Ctrl+Z.

- A configuração fica em `data/ia.json` (fora do Git). Também valem as variáveis `GEMINI_API_KEY`, `ANTHROPIC_API_KEY` e `OPENAI_API_KEY`.
- O Go procura o conector em `ESTUDIO_CONECTOR`, ao lado do executável, em `conector-ia/target/release` ou no `PATH`.
- Contrato: o Go executa `conector-ia --config data/ia.json`, escreve um pedido JSON na entrada (`acao`: `roteiro`, `melhorar`, `publicar`, `testar` ou `modelos`) e lê `{"ok":true,...}` ou `{"ok":false,"erro":"..."}` na saída.
- Cada pedido envia à IA só a ideia ou o prompt da cena (nunca imagens, vídeos ou outros dados do projeto).

## Testes

```powershell
go vet ./...
go test ./...
cd conector-ia; cargo test
```

Cobrem o projeto, a proteção contra outros sites, o envio de clipes, o corpo do pedido ao YouTube, o upload contra um servidor falso e uma montagem real com FFmpeg (pulada se o FFmpeg não estiver instalado). Os testes do conector em Rust usam servidores falsos (nenhuma chamada real, nenhuma chave). O envio real ao YouTube, o login com o Google e uma chamada real a Gemini, Claude ou OpenAI **não** têm teste automático.
