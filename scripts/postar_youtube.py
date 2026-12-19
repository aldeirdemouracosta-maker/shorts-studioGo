"""Envia um vídeo para o YouTube (Shorts) usando a API oficial, com agendamento opcional.

Uso:
    python postar_youtube.py post.json                 # mostra o resumo e pergunta antes de enviar
    python postar_youtube.py post.json --dry-run       # só mostra o que seria enviado
    python postar_youtube.py post.json --sim           # envia sem perguntar

post.json (gerado pelo botão "Exportar para o YouTube" do Estúdio de curtas):
    {
      "video": "curta.mp4",
      "titulo": "O anjo que alimentou Elias | 1 Reis 19",
      "texto": "Legenda e #shorts",
      "quando": "2026-12-20T18:00",     # hora local; vazio = fica privado, sem agendar
      "conteudo_ia": true
    }

Pré-requisitos: veja o README (client_secret.json do Google Cloud, mesma configuração da versão Go).
"""
import argparse
import json
import sys
from datetime import datetime, timezone
from pathlib import Path

SCOPES = ["https://www.googleapis.com/auth/youtube.upload"]
AQUI = Path(__file__).resolve().parent


def carregar_config(caminho: Path) -> dict:
    cfg = json.loads(caminho.read_text(encoding="utf-8-sig"))
    for campo in ("video", "titulo"):
        if not cfg.get(campo):
            sys.exit(f"Faltando '{campo}' em {caminho}")
    video = Path(cfg["video"])
    if not video.is_absolute():
        video = (caminho.parent / video).resolve()
    if not video.exists():
        sys.exit(f"Vídeo não encontrado: {video}")
    cfg["video"] = video
    if not cfg.get("conteudo_ia", False):
        sys.exit("Marque 'conteudo_ia': true. O YouTube exige declarar mídia sintética.")
    return cfg


def para_utc_iso(quando_local: str) -> str:
    """'2026-12-20T18:00' (hora do seu computador) -> '2026-12-20T20:00:00Z'."""
    dt = datetime.fromisoformat(quando_local).astimezone()  # assume fuso local
    return dt.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def montar_corpo(cfg: dict) -> dict:
    texto = cfg.get("texto", "")
    if "#shorts" not in texto.lower():
        texto = (texto + "\n\n#shorts").strip()
    status = {
        "privacyStatus": "private",          # agendado também começa privado
        "selfDeclaredMadeForKids": False,
        "containsSyntheticMedia": True,      # declara conteúdo gerado por IA
    }
    if cfg.get("quando"):
        status["publishAt"] = para_utc_iso(cfg["quando"])
    return {
        "snippet": {"title": cfg["titulo"][:100], "description": texto[:5000], "categoryId": "22"},
        "status": status,
    }


def autenticar(secrets: Path):
    from google.auth.transport.requests import Request
    from google.oauth2.credentials import Credentials
    from google_auth_oauthlib.flow import InstalledAppFlow

    token = AQUI / "token.json"
    cred = Credentials.from_authorized_user_file(str(token), SCOPES) if token.exists() else None
    if not cred or not cred.valid:
        if cred and cred.expired and cred.refresh_token:
            cred.refresh(Request())
        else:
            if not secrets.exists():
                sys.exit(f"Arquivo {secrets} não encontrado. Veja LEIA-ME_postagem.md.")
            cred = InstalledAppFlow.from_client_secrets_file(str(secrets), SCOPES).run_local_server(port=0)
        token.write_text(cred.to_json(), encoding="utf-8")
    return cred


def enviar(cfg: dict, corpo: dict, secrets: Path) -> str:
    from googleapiclient.discovery import build
    from googleapiclient.http import MediaFileUpload

    youtube = build("youtube", "v3", credentials=autenticar(secrets))
    midia = MediaFileUpload(str(cfg["video"]), chunksize=-1, resumable=True, mimetype="video/mp4")
    req = youtube.videos().insert(part="snippet,status", body=corpo, media_body=midia)
    resposta = None
    while resposta is None:
        progresso, resposta = req.next_chunk()
        if progresso:
            print(f"  enviado {int(progresso.progress() * 100)}%")
    return resposta["id"]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("config", type=Path)
    ap.add_argument("--secrets", type=Path, default=AQUI / "client_secret.json")
    ap.add_argument("--dry-run", action="store_true", help="não envia, só mostra")
    ap.add_argument("--sim", action="store_true", help="não pergunta antes de enviar")
    a = ap.parse_args()

    cfg = carregar_config(a.config)
    corpo = montar_corpo(cfg)
    print("Vídeo:", cfg["video"], f"({cfg['video'].stat().st_size / 1e6:.1f} MB)")
    print(json.dumps(corpo, ensure_ascii=False, indent=2))
    if a.dry_run:
        print("\n[simulação] Nada foi enviado.")
        return
    if not a.sim and input("\nEnviar para o YouTube agora? [s/N] ").strip().lower() != "s":
        sys.exit("Cancelado.")
    vid = enviar(cfg, corpo, a.secrets)
    print(f"\nPronto: https://youtu.be/{vid}  (abra o YouTube Studio para conferir)")


if __name__ == "__main__":
    main()
