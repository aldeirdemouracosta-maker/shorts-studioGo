use serde::Deserialize;
use std::collections::HashMap;
use std::path::Path;

/// Configuração de um provedor, como gravada em data/ia.json.
#[derive(Deserialize, Default, Clone, Debug)]
pub struct Prov {
    #[serde(default)]
    pub chave: String,
    #[serde(default)]
    pub modelo: String,
    #[serde(default)]
    pub base_url: String,
}

#[derive(Deserialize, Default, Debug)]
pub struct Config {
    /// provedor usado quando o pedido não diz qual
    #[serde(default)]
    pub ativo: String,
    #[serde(default)]
    pub provedores: HashMap<String, Prov>,
}

impl Config {
    /// Lê o arquivo; arquivo ausente vale configuração vazia (os padrões e as variáveis de ambiente ainda funcionam).
    pub fn carrega(caminho: &Path) -> Result<Config, String> {
        match std::fs::read_to_string(caminho) {
            Ok(txt) if txt.trim().is_empty() => Ok(Config::default()),
            Ok(txt) => serde_json::from_str(&txt).map_err(|e| format!("configuração de IA inválida: {e}")),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(Config::default()),
            Err(e) => Err(format!("não consegui ler a configuração de IA: {e}")),
        }
    }
}

struct Padrao {
    nome: &'static str,
    base: &'static str,
    modelo: &'static str,
    exige_chave: bool,
    env: &'static str,
}

const PADROES: [(&str, Padrao); 4] = [
    ("gemini", Padrao { nome: "Gemini", base: "https://generativelanguage.googleapis.com", modelo: "gemini-2.5-flash", exige_chave: true, env: "GEMINI_API_KEY" }),
    ("claude", Padrao { nome: "Claude", base: "https://api.anthropic.com", modelo: "claude-sonnet-5-5", exige_chave: true, env: "ANTHROPIC_API_KEY" }),
    ("openai", Padrao { nome: "OpenAI", base: "https://api.openai.com/v1", modelo: "gpt-4o-mini", exige_chave: true, env: "OPENAI_API_KEY" }),
    ("ollama", Padrao { nome: "Ollama", base: "http://127.0.0.1:11434", modelo: "llama3.2", exige_chave: false, env: "" }),
];

/// Provedor pronto para uso: endereço, modelo e chave já resolvidos.
#[derive(Debug, Clone)]
pub struct Alvo {
    pub provedor: String,
    pub nome: &'static str,
    pub base: String,
    pub modelo: String,
    pub chave: String,
}

/// Junta o que o usuário configurou com os padrões. A chave vem do arquivo ou, na falta, da variável de ambiente.
/// `modelo_pedido` (vindo da tela) tem prioridade sobre o configurado.
pub fn resolve(cfg: &Config, provedor: &str, modelo_pedido: &str) -> Result<Alvo, String> {
    let provedor = if provedor.trim().is_empty() { cfg.ativo.trim() } else { provedor.trim() };
    if provedor.is_empty() {
        return Err("escolha um provedor de IA na tela de IA".into());
    }
    let (_, pad) = PADROES
        .iter()
        .find(|(id, _)| *id == provedor)
        .ok_or_else(|| format!("provedor desconhecido: {provedor:?} (use gemini, claude, openai ou ollama)"))?;
    let user = cfg.provedores.get(provedor).cloned().unwrap_or_default();
    let pega = |u: &str, p: &str| if u.trim().is_empty() { p.trim().to_string() } else { u.trim().to_string() };
    let mut chave = user.chave.trim().to_string();
    if chave.is_empty() && !pad.env.is_empty() {
        chave = std::env::var(pad.env).unwrap_or_default().trim().to_string();
    }
    if pad.exige_chave && chave.is_empty() {
        return Err(format!("falta a chave de API do {}: informe na tela de IA", pad.nome));
    }
    let base = pega(&user.base_url, pad.base).trim_end_matches('/').to_string();
    if !(base.starts_with("http://") || base.starts_with("https://")) {
        return Err(format!("o endereço do {} precisa começar com http:// ou https://", pad.nome));
    }
    let modelo = if !modelo_pedido.trim().is_empty() { modelo_pedido.trim().to_string() } else { pega(&user.modelo, pad.modelo) };
    Ok(Alvo { provedor: provedor.to_string(), nome: pad.nome, base, modelo, chave })
}

#[cfg(test)]
mod testes {
    use super::*;

    fn cfg(json: &str) -> Config {
        serde_json::from_str(json).unwrap()
    }

    #[test]
    fn padroes_sem_configuracao() {
        let a = resolve(&Config::default(), "ollama", "").unwrap();
        assert_eq!(a.base, "http://127.0.0.1:11434");
        assert_eq!(a.modelo, "llama3.2");
        assert!(a.chave.is_empty());
    }

    #[test]
    fn chave_obrigatoria_e_modelo_pedido() {
        // a variável de ambiente poderia mascarar o teste
        std::env::remove_var("OPENAI_API_KEY");
        let e = resolve(&Config::default(), "openai", "").unwrap_err();
        assert!(e.contains("OpenAI") && e.contains("chave"), "{e}");
        let c = cfg(r#"{"provedores":{"openai":{"chave":" k1 ","modelo":"m-config","base_url":"https://x.test/v1/"}}}"#);
        let a = resolve(&c, "openai", "").unwrap();
        assert_eq!((a.chave.as_str(), a.modelo.as_str(), a.base.as_str()), ("k1", "m-config", "https://x.test/v1"));
        assert_eq!(resolve(&c, "openai", "m-tela").unwrap().modelo, "m-tela");
    }

    #[test]
    fn provedor_e_endereco_invalidos() {
        assert!(resolve(&Config::default(), "xyz", "").is_err());
        let c = cfg(r#"{"provedores":{"ollama":{"base_url":"ftp://x"}}}"#);
        assert!(resolve(&c, "ollama", "").unwrap_err().contains("http"));
    }

    #[test]
    fn provedor_ativo_vale_quando_o_pedido_nao_diz() {
        let c = cfg(r#"{"ativo":"ollama"}"#);
        assert_eq!(resolve(&c, "", "").unwrap().provedor, "ollama");
        assert_eq!(resolve(&c, "  ", "").unwrap().provedor, "ollama");
        assert!(resolve(&Config::default(), "", "").unwrap_err().contains("escolha"));
    }

    #[test]
    fn arquivo_ausente_ou_vazio() {
        let dir = std::env::temp_dir().join("conector-ia-teste-cfg");
        std::fs::create_dir_all(&dir).unwrap();
        assert!(Config::carrega(&dir.join("nao-existe.json")).unwrap().provedores.is_empty());
        let v = dir.join("vazio.json");
        std::fs::write(&v, "  \n").unwrap();
        assert!(Config::carrega(&v).unwrap().provedores.is_empty());
        let r = dir.join("ruim.json");
        std::fs::write(&r, "{ nao").unwrap();
        assert!(Config::carrega(&r).is_err());
    }
}
