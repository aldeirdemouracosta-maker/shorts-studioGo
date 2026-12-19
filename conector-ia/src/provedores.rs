//! Um adaptador por provedor. Todos recebem uma instrução de sistema e uma mensagem do usuário
//! e devolvem o texto da resposta.

use crate::config::Alvo;
use crate::util::corta;
use serde_json::{json, Value};
use std::time::Duration;

const TEMPO_LIMITE: Duration = Duration::from_secs(110);
const TEMPERATURA: f64 = 0.8;

fn agente() -> ureq::Agent {
    ureq::AgentBuilder::new().timeout(TEMPO_LIMITE).build()
}

/// Traduz o erro de rede ou de status para uma frase que ajuda a corrigir. Nunca inclui a chave.
fn erro_http(alvo: &Alvo, e: ureq::Error) -> String {
    match e {
        ureq::Error::Status(codigo, resp) => {
            let corpo = resp.into_string().unwrap_or_default();
            let detalhe = mensagem_do_erro(&corpo);
            let dica = match codigo {
                401 | 403 => " (confira a chave de API)",
                404 => " (confira o nome do modelo)",
                429 => " (limite de uso atingido; espere um pouco)",
                _ => "",
            };
            format!("{} respondeu {}{}{}", alvo.nome, codigo, dica, if detalhe.is_empty() { String::new() } else { format!(": {detalhe}") })
        }
        ureq::Error::Transport(t) => {
            if alvo.provedor == "ollama" {
                format!("o Ollama não respondeu em {}; ele está aberto? ({})", alvo.base, t.kind())
            } else {
                format!("não consegui falar com {} em {} ({})", alvo.nome, alvo.base, t.kind())
            }
        }
    }
}

/// Pega a mensagem de erro dos formatos de cada provedor; se não reconhecer, usa o começo do corpo.
fn mensagem_do_erro(corpo: &str) -> String {
    if let Ok(v) = serde_json::from_str::<Value>(corpo) {
        for caminho in [&["error", "message"][..], &["error"][..], &["message"][..]] {
            let mut atual = &v;
            let mut ok = true;
            for k in caminho {
                match atual.get(*k) {
                    Some(x) => atual = x,
                    None => {
                        ok = false;
                        break;
                    }
                }
            }
            if ok {
                if let Some(s) = atual.as_str() {
                    return corta(s, 300);
                }
            }
        }
    }
    corta(corpo, 200)
}

fn texto_ou_erro(alvo: &Alvo, v: &Value, achado: Option<String>) -> Result<String, String> {
    match achado {
        Some(t) if !t.trim().is_empty() => Ok(t),
        _ => {
            let _ = v;
            Err(format!("{} devolveu uma resposta vazia", alvo.nome))
        }
    }
}

/// Envia a pergunta ao provedor do `alvo`. Com `json_puro`, pede resposta em JSON quando a API tem esse recurso.
pub fn pergunta(alvo: &Alvo, sistema: &str, usuario: &str, json_puro: bool) -> Result<String, String> {
    match alvo.provedor.as_str() {
        "gemini" => gemini(alvo, sistema, usuario, json_puro),
        "claude" => claude(alvo, sistema, usuario),
        "openai" => openai(alvo, sistema, usuario, json_puro),
        "ollama" => ollama(alvo, sistema, usuario, json_puro),
        outro => Err(format!("provedor desconhecido: {outro}")),
    }
}

fn gemini(alvo: &Alvo, sistema: &str, usuario: &str, json_puro: bool) -> Result<String, String> {
    let url = format!("{}/v1beta/models/{}:generateContent", alvo.base, alvo.modelo);
    let mut geracao = json!({ "temperature": TEMPERATURA });
    if json_puro {
        geracao["responseMimeType"] = json!("application/json");
    }
    let corpo = json!({
        "systemInstruction": { "parts": [{ "text": sistema }] },
        "contents": [{ "role": "user", "parts": [{ "text": usuario }] }],
        "generationConfig": geracao,
    });
    let v: Value = agente()
        .post(&url)
        .set("x-goog-api-key", &alvo.chave)
        .send_json(corpo)
        .map_err(|e| erro_http(alvo, e))?
        .into_json()
        .map_err(|e| format!("resposta ilegível do Gemini: {e}"))?;
    if let Some(motivo) = v.pointer("/promptFeedback/blockReason").and_then(Value::as_str) {
        return Err(format!("o Gemini recusou o pedido ({motivo}); reescreva a ideia"));
    }
    let achado = v.pointer("/candidates/0/content/parts").and_then(Value::as_array).map(|ps| {
        ps.iter().filter_map(|p| p.get("text").and_then(Value::as_str)).collect::<Vec<_>>().join("")
    });
    texto_ou_erro(alvo, &v, achado)
}

fn claude(alvo: &Alvo, sistema: &str, usuario: &str) -> Result<String, String> {
    let url = format!("{}/v1/messages", alvo.base);
    let corpo = json!({
        "model": alvo.modelo,
        "max_tokens": 4096,
        "temperature": TEMPERATURA,
        "system": sistema,
        "messages": [{ "role": "user", "content": usuario }],
    });
    let v: Value = agente()
        .post(&url)
        .set("x-api-key", &alvo.chave)
        .set("anthropic-version", "2023-06-01")
        .send_json(corpo)
        .map_err(|e| erro_http(alvo, e))?
        .into_json()
        .map_err(|e| format!("resposta ilegível do Claude: {e}"))?;
    let achado = v.get("content").and_then(Value::as_array).map(|bs| {
        bs.iter()
            .filter(|b| b.get("type").and_then(Value::as_str) == Some("text"))
            .filter_map(|b| b.get("text").and_then(Value::as_str))
            .collect::<Vec<_>>()
            .join("")
    });
    texto_ou_erro(alvo, &v, achado)
}

/// OpenAI e qualquer serviço compatível (Groq, OpenRouter, LM Studio...): basta trocar o endereço base.
fn openai(alvo: &Alvo, sistema: &str, usuario: &str, json_puro: bool) -> Result<String, String> {
    let url = format!("{}/chat/completions", alvo.base);
    let mut corpo = json!({
        "model": alvo.modelo,
        "temperature": TEMPERATURA,
        "messages": [
            { "role": "system", "content": sistema },
            { "role": "user", "content": usuario },
        ],
    });
    // o modo JSON só é garantido na OpenAI; serviços compatíveis às vezes recusam o campo
    if json_puro && alvo.base.contains("api.openai.com") {
        corpo["response_format"] = json!({ "type": "json_object" });
    }
    let mut req = agente().post(&url);
    if !alvo.chave.is_empty() {
        req = req.set("Authorization", &format!("Bearer {}", alvo.chave));
    }
    let v: Value = req
        .send_json(corpo)
        .map_err(|e| erro_http(alvo, e))?
        .into_json()
        .map_err(|e| format!("resposta ilegível da OpenAI: {e}"))?;
    let achado = v.pointer("/choices/0/message/content").and_then(Value::as_str).map(str::to_string);
    texto_ou_erro(alvo, &v, achado)
}

fn ollama(alvo: &Alvo, sistema: &str, usuario: &str, json_puro: bool) -> Result<String, String> {
    let url = format!("{}/api/chat", alvo.base);
    let mut corpo = json!({
        "model": alvo.modelo,
        "stream": false,
        "options": { "temperature": TEMPERATURA },
        "messages": [
            { "role": "system", "content": sistema },
            { "role": "user", "content": usuario },
        ],
    });
    if json_puro {
        corpo["format"] = json!("json");
    }
    let v: Value = agente()
        .post(&url)
        .send_json(corpo)
        .map_err(|e| erro_http(alvo, e))?
        .into_json()
        .map_err(|e| format!("resposta ilegível do Ollama: {e}"))?;
    let achado = v.pointer("/message/content").and_then(Value::as_str).map(str::to_string);
    texto_ou_erro(alvo, &v, achado)
}

/// Modelos instalados no Ollama (os outros provedores usam o nome digitado na tela).
pub fn modelos_ollama(alvo: &Alvo) -> Result<Vec<String>, String> {
    let url = format!("{}/api/tags", alvo.base);
    let v: Value = agente()
        .get(&url)
        .call()
        .map_err(|e| erro_http(alvo, e))?
        .into_json()
        .map_err(|e| format!("resposta ilegível do Ollama: {e}"))?;
    Ok(v.get("models")
        .and_then(Value::as_array)
        .map(|ms| ms.iter().filter_map(|m| m.get("name").and_then(Value::as_str)).map(str::to_string).collect())
        .unwrap_or_default())
}

#[cfg(test)]
pub mod falso {
    //! Servidor HTTP mínimo para os testes: devolve uma resposta fixa e guarda o pedido recebido.
    use std::io::{Read, Write};
    use std::net::TcpListener;
    use std::sync::mpsc::{channel, Receiver};
    use std::thread;

    pub struct Recebido {
        pub linha: String,
        pub cabecalhos: String,
        pub corpo: String,
    }

    pub fn servidor(status: u16, resposta: &str) -> (String, Receiver<Recebido>) {
        let ouvinte = TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("http://{}", ouvinte.local_addr().unwrap());
        let (tx, rx) = channel();
        let resposta = resposta.to_string();
        thread::spawn(move || {
            let (mut s, _) = ouvinte.accept().unwrap();
            let mut dados = Vec::new();
            let mut buf = [0u8; 4096];
            let (cab_fim, tam) = loop {
                let n = s.read(&mut buf).unwrap();
                dados.extend_from_slice(&buf[..n]);
                if let Some(p) = dados.windows(4).position(|w| w == b"\r\n\r\n") {
                    let cab = String::from_utf8_lossy(&dados[..p]).to_lowercase();
                    let tam = cab
                        .lines()
                        .find_map(|l| l.strip_prefix("content-length:").map(|v| v.trim().parse::<usize>().unwrap()))
                        .unwrap_or(0);
                    break (p + 4, tam);
                }
                if n == 0 {
                    break (dados.len(), 0);
                }
            };
            while dados.len() < cab_fim + tam {
                let n = s.read(&mut buf).unwrap();
                if n == 0 {
                    break;
                }
                dados.extend_from_slice(&buf[..n]);
            }
            let cab = String::from_utf8_lossy(&dados[..cab_fim.saturating_sub(4)]).to_string();
            let (linha, resto) = cab.split_once("\r\n").unwrap_or((&cab, ""));
            let _ = tx.send(Recebido {
                linha: linha.to_string(),
                cabecalhos: resto.to_lowercase(),
                corpo: String::from_utf8_lossy(&dados[cab_fim..]).to_string(),
            });
            let txt = match status {
                200 => "OK",
                401 => "Unauthorized",
                404 => "Not Found",
                429 => "Too Many Requests",
                _ => "Error",
            };
            let msg = format!(
                "HTTP/1.1 {status} {txt}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{resposta}",
                resposta.len()
            );
            let _ = s.write_all(msg.as_bytes());
        });
        (url, rx)
    }
}

#[cfg(test)]
mod testes {
    use super::falso::servidor;
    use super::*;

    fn alvo(provedor: &str, nome: &'static str, base: &str, chave: &str) -> Alvo {
        Alvo { provedor: provedor.into(), nome, base: base.into(), modelo: "modelo-x".into(), chave: chave.into() }
    }

    #[test]
    fn gemini_manda_chave_no_cabecalho_e_junta_as_partes() {
        let (url, rx) = servidor(200, r#"{"candidates":[{"content":{"parts":[{"text":"ola "},{"text":"mundo"}]}}]}"#);
        let r = pergunta(&alvo("gemini", "Gemini", &url, "CHAVE-SECRETA"), "SISTEMA", "USUARIO", true).unwrap();
        assert_eq!(r, "ola mundo");
        let p = rx.recv().unwrap();
        assert!(p.linha.starts_with("POST /v1beta/models/modelo-x:generateContent "), "{}", p.linha);
        assert!(!p.linha.contains("CHAVE-SECRETA"), "a chave não pode ir na URL");
        assert!(p.cabecalhos.contains("x-goog-api-key: chave-secreta"));
        let c: Value = serde_json::from_str(&p.corpo).unwrap();
        assert_eq!(c["systemInstruction"]["parts"][0]["text"], "SISTEMA");
        assert_eq!(c["contents"][0]["parts"][0]["text"], "USUARIO");
        assert_eq!(c["generationConfig"]["responseMimeType"], "application/json");
    }

    #[test]
    fn gemini_bloqueio_vira_mensagem() {
        let (url, _rx) = servidor(200, r#"{"promptFeedback":{"blockReason":"SAFETY"}}"#);
        let e = pergunta(&alvo("gemini", "Gemini", &url, "k"), "s", "u", true).unwrap_err();
        assert!(e.contains("recusou") && e.contains("SAFETY"), "{e}");
    }

    #[test]
    fn claude_usa_cabecalhos_e_ignora_blocos_que_nao_sao_texto() {
        let (url, rx) = servidor(200, r#"{"content":[{"type":"thinking","thinking":"x"},{"type":"text","text":"resposta"}]}"#);
        let r = pergunta(&alvo("claude", "Claude", &url, "sk-ant-segredo"), "SIS", "USU", true).unwrap();
        assert_eq!(r, "resposta");
        let p = rx.recv().unwrap();
        assert!(p.linha.starts_with("POST /v1/messages "));
        assert!(p.cabecalhos.contains("x-api-key: sk-ant-segredo"));
        assert!(p.cabecalhos.contains("anthropic-version: 2023-06-01"));
        let c: Value = serde_json::from_str(&p.corpo).unwrap();
        assert_eq!(c["system"], "SIS");
        assert_eq!(c["messages"][0]["content"], "USU");
        assert_eq!(c["model"], "modelo-x");
    }

    #[test]
    fn openai_usa_bearer_e_modo_json_so_na_openai() {
        let (url, rx) = servidor(200, r#"{"choices":[{"message":{"content":"ok!"}}]}"#);
        let r = pergunta(&alvo("openai", "OpenAI", &url, "sk-1"), "S", "U", true).unwrap();
        assert_eq!(r, "ok!");
        let p = rx.recv().unwrap();
        assert!(p.linha.starts_with("POST /chat/completions "));
        assert!(p.cabecalhos.contains("authorization: bearer sk-1"));
        let c: Value = serde_json::from_str(&p.corpo).unwrap();
        assert!(c.get("response_format").is_none(), "serviço compatível não recebe response_format");
        assert_eq!(c["messages"][0]["role"], "system");
    }

    #[test]
    fn openai_sem_chave_nao_manda_cabecalho() {
        let (url, rx) = servidor(200, r#"{"choices":[{"message":{"content":"x"}}]}"#);
        pergunta(&alvo("openai", "OpenAI", &url, ""), "S", "U", false).unwrap();
        assert!(!rx.recv().unwrap().cabecalhos.contains("authorization"));
    }

    #[test]
    fn ollama_pede_json_e_nao_usa_stream() {
        let (url, rx) = servidor(200, r#"{"message":{"role":"assistant","content":"{\"a\":1}"}}"#);
        let r = pergunta(&alvo("ollama", "Ollama", &url, ""), "S", "U", true).unwrap();
        assert_eq!(r, "{\"a\":1}");
        let c: Value = serde_json::from_str(&rx.recv().unwrap().corpo).unwrap();
        assert_eq!(c["stream"], false);
        assert_eq!(c["format"], "json");
    }

    #[test]
    fn modelos_do_ollama() {
        let (url, rx) = servidor(200, r#"{"models":[{"name":"llama3.2:latest"},{"name":"qwen2.5:7b"}]}"#);
        let ms = modelos_ollama(&alvo("ollama", "Ollama", &url, "")).unwrap();
        assert_eq!(ms, vec!["llama3.2:latest", "qwen2.5:7b"]);
        assert!(rx.recv().unwrap().linha.starts_with("GET /api/tags "));
    }

    #[test]
    fn erros_de_status_trazem_dica_sem_vazar_a_chave() {
        for (codigo, trecho) in [(401, "chave"), (404, "modelo"), (429, "limite")] {
            let (url, _rx) = servidor(codigo, r#"{"error":{"message":"deu ruim aqui"}}"#);
            let e = pergunta(&alvo("openai", "OpenAI", &url, "SEGREDO123"), "s", "u", false).unwrap_err();
            assert!(e.contains(&codigo.to_string()) && e.contains(trecho) && e.contains("deu ruim aqui"), "{e}");
            assert!(!e.contains("SEGREDO123"));
        }
    }

    #[test]
    fn ollama_fechado_explica() {
        // porta que ninguém ouve
        let porta = std::net::TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port();
        let e = pergunta(&alvo("ollama", "Ollama", &format!("http://127.0.0.1:{porta}"), ""), "s", "u", false).unwrap_err();
        assert!(e.contains("Ollama") && e.contains("aberto"), "{e}");
    }

    #[test]
    fn resposta_vazia_e_erro() {
        let (url, _rx) = servidor(200, r#"{"choices":[{"message":{"content":"  "}}]}"#);
        let e = pergunta(&alvo("openai", "OpenAI", &url, "k"), "s", "u", false).unwrap_err();
        assert!(e.contains("vazia"), "{e}");
    }
}
