//! O que o app pede à IA: montar um roteiro, melhorar um prompt, testar a conexão, listar modelos.

use crate::config::{resolve, Config};
use crate::provedores::{modelos_ollama, pergunta};
use crate::util::{campo, corta, extrai_json};
use serde::Deserialize;
use serde_json::{json, Value};

pub const MAX_CENAS: u32 = 12;

#[derive(Deserialize, Default, Debug)]
pub struct Pedido {
    pub acao: String,
    #[serde(default)]
    pub provedor: String,
    #[serde(default)]
    pub modelo: String,
    #[serde(default)]
    pub ideia: String,
    #[serde(default)]
    pub n_cenas: u32,
    #[serde(default)]
    pub estilo: String,
    #[serde(default)]
    pub prompt: String,
    #[serde(default)]
    pub instrucao: String,
    #[serde(default)]
    pub plataforma: String,
}

const SISTEMA_ROTEIRO: &str = "Você é roteirista de vídeos curtos verticais (9:16) para YouTube Shorts, TikTok e Reels, feitos com geradores de vídeo por IA. Cada cena dura cerca de 4 segundos. \
Responda SOMENTE com um objeto JSON, sem texto fora dele, neste formato: \
{\"nome\": \"nome curto do projeto\", \
\"estilo\": \"bloco de estilo visual em inglês (imagem, luz, cores, época), reaproveitado no início de todo prompt\", \
\"negativo\": \"o que o gerador deve evitar, em inglês\", \
\"cenas\": [{\"plano\": \"tipo de plano em português, até 4 palavras\", \"acao\": \"o que acontece, uma frase em português\", \"prompt\": \"prompt em inglês para o gerador de vídeo: 1 a 3 frases com sujeito, ação, câmera e luz, sem repetir o bloco de estilo\"}], \
\"titulo\": \"título de até 90 caracteres\", \"legenda\": \"legenda curta com 3 hashtags\"}. \
O gerador de vídeo trata cada prompt isoladamente e não conhece os personagens pelo nome. Por isso, antes de escrever as cenas, defina para cada personagem uma descrição fixa em inglês (idade, rosto, cabelo, barba, roupa e cores) e copie essa descrição, palavra por palavra, em todo prompt em que ele aparece. Nunca se refira a um personagem só pelo nome, por pronome ou por uma descrição resumida. Faça o mesmo com objetos e lugares que voltam em outra cena. Não use marcas, pessoas reais nem conteúdo que os geradores de vídeo costumam recusar.";

const SISTEMA_MELHORAR: &str = "Você melhora prompts para geradores de vídeo por IA. Responda SOMENTE com um objeto JSON no formato {\"prompt\": \"...\"}. \
Mantenha o sentido da cena, escreva em inglês, em 1 a 3 frases, com sujeito, ação, câmera, luz e movimento. Copie sem alterar as descrições de personagens (idade, rosto, cabelo, barba, roupa e cores) que já estiverem no prompt. Não repita o bloco de estilo.";

fn faz_roteiro(cfg: &Config, p: &Pedido) -> Result<Value, String> {
    let ideia = corta(&p.ideia, 2000);
    if ideia.is_empty() {
        return Err("descreva a ideia do vídeo".into());
    }
    let n = if p.n_cenas == 0 { 6 } else { p.n_cenas.min(MAX_CENAS) };
    let alvo = resolve(cfg, &p.provedor, &p.modelo)?;
    let mut usuario = format!("Ideia: {ideia}\nNúmero de cenas: {n}");
    let estilo = corta(&p.estilo, 1500);
    if !estilo.is_empty() {
        usuario += &format!("\nEstilo visual desejado: {estilo}");
    }
    let texto = pergunta(&alvo, SISTEMA_ROTEIRO, &usuario, true)?;
    let v = extrai_json(&texto)?;
    normaliza_roteiro(&v, n as usize)
}

/// Confere e limpa o que a IA devolveu, com os mesmos limites de tamanho dos campos da tela.
pub fn normaliza_roteiro(v: &Value, n: usize) -> Result<Value, String> {
    let brutas = v.get("cenas").and_then(Value::as_array).ok_or("a IA não devolveu a lista de cenas")?;
    let mut cenas = Vec::new();
    for (i, c) in brutas.iter().take(n).enumerate() {
        let prompt = campo(c, "prompt", 1200);
        if prompt.is_empty() {
            return Err(format!("a IA devolveu a cena {} sem prompt; tente de novo", i + 1));
        }
        let plano = campo(c, "plano", 80);
        let acao = campo(c, "acao", 200);
        cenas.push(json!({
            "plano": if plano.is_empty() { format!("Plano {}", i + 1) } else { plano },
            "acao": acao,
            "prompt": prompt,
        }));
    }
    if cenas.is_empty() {
        return Err("a IA não devolveu nenhuma cena".into());
    }
    Ok(json!({
        "ok": true,
        "nome": campo(v, "nome", 60),
        "estilo": campo(v, "estilo", 1500),
        "negativo": campo(v, "negativo", 500),
        "titulo": campo(v, "titulo", 100),
        "legenda": campo(v, "legenda", 500),
        "cenas": cenas,
    }))
}

fn melhora(cfg: &Config, p: &Pedido) -> Result<Value, String> {
    let prompt = corta(&p.prompt, 2000);
    if prompt.is_empty() {
        return Err("a cena ainda não tem prompt para melhorar".into());
    }
    let alvo = resolve(cfg, &p.provedor, &p.modelo)?;
    let pedido = corta(&p.instrucao, 500);
    let pedido = if pedido.is_empty() { "deixe mais cinematográfico e específico".to_string() } else { pedido };
    let mut usuario = format!("Prompt atual: {prompt}\nPedido: {pedido}");
    let estilo = corta(&p.estilo, 1500);
    if !estilo.is_empty() {
        usuario += &format!("\nBloco de estilo do projeto (não repita): {estilo}");
    }
    let texto = pergunta(&alvo, SISTEMA_MELHORAR, &usuario, true)?;
    let novo = campo(&extrai_json(&texto)?, "prompt", 1200);
    if novo.is_empty() {
        return Err("a IA não devolveu o prompt melhorado".into());
    }
    Ok(json!({ "ok": true, "prompt": novo }))
}

const SISTEMA_PUBLICAR: &str = "Você escreve título e legenda para vídeos curtos verticais. Responda SOMENTE com um objeto JSON no formato {\"titulo\": \"...\", \"texto\": \"...\"}. \
Escreva em português, sem exageros nem promessas falsas, e termine a legenda com 3 hashtags relevantes. Descreva só o que o vídeo mostra.";

/// Regras de cada plataforma: nome, limite do título e orientação de tom.
fn regras(plataforma: &str) -> Option<(&'static str, usize, &'static str)> {
    match plataforma {
        "yt" => Some(("YouTube Shorts", 100, "título de até 90 caracteres que desperte curiosidade; legenda de 1 a 3 frases, inclua #shorts")),
        "tt" => Some(("TikTok", 100, "título curto de até 60 caracteres; legenda direta de até 150 caracteres")),
        "ig" => Some(("Instagram Reels", 100, "título curto de até 60 caracteres; legenda de até 220 caracteres, tom pessoal")),
        _ => None,
    }
}

fn publica(cfg: &Config, p: &Pedido) -> Result<Value, String> {
    let (nome, max_titulo, guia) = regras(&p.plataforma).ok_or("plataforma desconhecida (use yt, tt ou ig)")?;
    let resumo = corta(&p.ideia, 2000);
    if resumo.is_empty() {
        return Err("o vídeo ainda não tem cenas para resumir".into());
    }
    let alvo = resolve(cfg, &p.provedor, &p.modelo)?;
    let usuario = format!("Plataforma: {nome}\nRegras: {guia}\nO que acontece no vídeo, cena a cena:\n{resumo}");
    let texto = pergunta(&alvo, SISTEMA_PUBLICAR, &usuario, true)?;
    let v = extrai_json(&texto)?;
    let titulo = campo(&v, "titulo", max_titulo);
    let legenda = campo(&v, "texto", 500);
    if titulo.is_empty() || legenda.is_empty() {
        return Err("a IA não devolveu título e legenda".into());
    }
    Ok(json!({ "ok": true, "titulo": titulo, "texto": legenda }))
}

fn testa(cfg: &Config, p: &Pedido) -> Result<Value, String> {
    let alvo = resolve(cfg, &p.provedor, &p.modelo)?;
    let r = pergunta(&alvo, "Responda apenas com a palavra: ok", "Teste de conexão.", false)?;
    Ok(json!({ "ok": true, "modelo": alvo.modelo, "resposta": corta(&r, 80) }))
}

fn lista_modelos(cfg: &Config, p: &Pedido) -> Result<Value, String> {
    let alvo = resolve(cfg, &p.provedor, &p.modelo)?;
    if alvo.provedor != "ollama" {
        return Ok(json!({ "ok": true, "modelos": [] }));
    }
    Ok(json!({ "ok": true, "modelos": modelos_ollama(&alvo)? }))
}

/// Executa um pedido e devolve sempre um JSON: `{"ok":true,...}` ou `{"ok":false,"erro":"..."}`.
pub fn executa(cfg: &Config, p: &Pedido) -> Value {
    let r = match p.acao.as_str() {
        "roteiro" => faz_roteiro(cfg, p),
        "melhorar" => melhora(cfg, p),
        "publicar" => publica(cfg, p),
        "testar" => testa(cfg, p),
        "modelos" => lista_modelos(cfg, p),
        outra => Err(format!("ação desconhecida: {outra:?}")),
    };
    r.unwrap_or_else(|erro| json!({ "ok": false, "erro": erro }))
}

#[cfg(test)]
mod testes {
    use super::*;
    use crate::provedores::falso::servidor;

    fn cfg_ollama(url: &str) -> Config {
        serde_json::from_value(json!({ "provedores": { "ollama": { "base_url": url, "modelo": "m" } } })).unwrap()
    }

    fn pedido(acao: &str) -> Pedido {
        Pedido { acao: acao.into(), provedor: "ollama".into(), ..Default::default() }
    }

    fn resposta_ollama(conteudo: &str) -> String {
        json!({ "message": { "role": "assistant", "content": conteudo } }).to_string()
    }

    #[test]
    fn roteiro_de_ponta_a_ponta() {
        let modelo = json!({
            "nome": "Elias e o anjo", "estilo": "Cinematic, warm light", "negativo": "text, watermark",
            "titulo": "O anjo que alimentou Elias", "legenda": "Deus provê #fé #bíblia #elias",
            "cenas": [
                {"plano": "Geral", "acao": "Deserto ao entardecer", "prompt": "Wide shot of the desert at dusk."},
                {"plano": "", "acao": "Elias dorme", "prompt": "Close-up of Elijah asleep."},
                {"plano": "Detalhe", "acao": "Pão e jarro", "prompt": "Bread on coals."}
            ]
        })
        .to_string();
        let (url, rx) = servidor(200, &resposta_ollama(&format!("```json\n{modelo}\n```")));
        let mut p = pedido("roteiro");
        p.ideia = "Elias é alimentado por um anjo".into();
        p.n_cenas = 2;
        let r = executa(&cfg_ollama(&url), &p);
        assert_eq!(r["ok"], true, "{r}");
        assert_eq!(r["cenas"].as_array().unwrap().len(), 2, "limita ao número pedido");
        assert_eq!(r["cenas"][1]["plano"], "Plano 2", "plano vazio ganha um nome");
        assert_eq!(r["titulo"], "O anjo que alimentou Elias");
        let enviado: Value = serde_json::from_str(&rx.recv().unwrap().corpo).unwrap();
        let usuario = enviado["messages"][1]["content"].as_str().unwrap();
        assert!(usuario.contains("Elias é alimentado por um anjo") && usuario.contains("Número de cenas: 2"), "{usuario}");
    }

    #[test]
    fn roteiro_sem_ideia_nem_chamada() {
        // sem servidor: se tentasse chamar, falharia por outro motivo
        let r = executa(&cfg_ollama("http://127.0.0.1:9"), &pedido("roteiro"));
        assert_eq!(r["ok"], false);
        assert!(r["erro"].as_str().unwrap().contains("ideia"));
    }

    #[test]
    fn normaliza_rejeita_cena_sem_prompt_e_lista_vazia() {
        let e = normaliza_roteiro(&json!({"cenas":[{"plano":"a","prompt":"ok"},{"plano":"b","acao":"x"}]}), 5).unwrap_err();
        assert!(e.contains("cena 2"), "{e}");
        assert!(normaliza_roteiro(&json!({"cenas":[]}), 5).is_err());
        assert!(normaliza_roteiro(&json!({"outra":1}), 5).is_err());
    }

    #[test]
    fn normaliza_respeita_limites_dos_campos() {
        let longo = "x".repeat(5000);
        let r = normaliza_roteiro(&json!({"titulo": longo, "cenas":[{"plano": longo, "acao": longo, "prompt": longo}]}), 3).unwrap();
        assert_eq!(r["titulo"].as_str().unwrap().len(), 100);
        assert_eq!(r["cenas"][0]["plano"].as_str().unwrap().len(), 80);
        assert_eq!(r["cenas"][0]["acao"].as_str().unwrap().len(), 200);
        assert_eq!(r["cenas"][0]["prompt"].as_str().unwrap().len(), 1200);
    }

    #[test]
    fn melhorar_prompt() {
        let (url, rx) = servidor(200, &resposta_ollama(r#"{"prompt":"Slow dolly-in on Elijah asleep, golden hour rim light."}"#));
        let mut p = pedido("melhorar");
        p.prompt = "Elijah asleep".into();
        p.instrucao = "mais luz dourada".into();
        p.estilo = "Cinematic".into();
        let r = executa(&cfg_ollama(&url), &p);
        assert_eq!(r["prompt"], "Slow dolly-in on Elijah asleep, golden hour rim light.");
        let usuario = serde_json::from_str::<Value>(&rx.recv().unwrap().corpo).unwrap()["messages"][1]["content"].as_str().unwrap().to_string();
        assert!(usuario.contains("Elijah asleep") && usuario.contains("mais luz dourada") && usuario.contains("não repita"), "{usuario}");
        assert_eq!(executa(&cfg_ollama(&url), &pedido("melhorar"))["ok"], false);
    }

    #[test]
    fn publicar_titulo_e_legenda() {
        let longo = "t".repeat(300);
        let (url, rx) = servidor(200, &resposta_ollama(&json!({"titulo": longo, "texto": "Legenda #a #b #c"}).to_string()));
        let mut p = pedido("publicar");
        p.plataforma = "tt".into();
        p.ideia = "Cena 1: deserto".into();
        let r = executa(&cfg_ollama(&url), &p);
        assert_eq!(r["ok"], true, "{r}");
        assert_eq!(r["titulo"].as_str().unwrap().len(), 100, "título limitado");
        assert_eq!(r["texto"], "Legenda #a #b #c");
        let usuario = serde_json::from_str::<Value>(&rx.recv().unwrap().corpo).unwrap()["messages"][1]["content"].as_str().unwrap().to_string();
        assert!(usuario.contains("TikTok") && usuario.contains("Cena 1: deserto"), "{usuario}");
        p.plataforma = "x".into();
        assert!(executa(&cfg_ollama(&url), &p)["erro"].as_str().unwrap().contains("plataforma"));
        let mut q = pedido("publicar");
        q.plataforma = "yt".into();
        assert!(executa(&cfg_ollama(&url), &q)["erro"].as_str().unwrap().contains("cenas"));
    }

    #[test]
    fn testar_e_modelos() {
        let (url, _rx) = servidor(200, &resposta_ollama("ok"));
        let r = executa(&cfg_ollama(&url), &pedido("testar"));
        assert_eq!((r["ok"].clone(), r["resposta"].clone(), r["modelo"].clone()), (json!(true), json!("ok"), json!("m")));
        let (url, _rx) = servidor(200, r#"{"models":[{"name":"a"},{"name":"b"}]}"#);
        assert_eq!(executa(&cfg_ollama(&url), &pedido("modelos"))["modelos"], json!(["a", "b"]));
        // os outros provedores não listam: nada de chamada de rede
        let mut p = pedido("modelos");
        p.provedor = "claude".into();
        let c: Config = serde_json::from_value(json!({"provedores":{"claude":{"chave":"k"}}})).unwrap();
        assert_eq!(executa(&c, &p)["modelos"], json!([]));
    }

    #[test]
    fn acao_desconhecida_e_chave_faltando() {
        assert_eq!(executa(&Config::default(), &pedido("dancar"))["ok"], false);
        std::env::remove_var("GEMINI_API_KEY");
        let mut p = pedido("testar");
        p.provedor = "gemini".into();
        let r = executa(&Config::default(), &p);
        assert!(r["erro"].as_str().unwrap().contains("chave"), "{r}");
    }
}
