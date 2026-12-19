use serde_json::Value;

/// Corta o texto em `max` caracteres (não bytes), sem quebrar letras acentuadas.
pub fn corta(s: &str, max: usize) -> String {
    s.trim().chars().take(max).collect()
}

/// Acha o objeto JSON dentro da resposta de um modelo, mesmo com cerca de código (```json) ou texto ao redor.
pub fn extrai_json(texto: &str) -> Result<Value, String> {
    let t = texto.trim();
    let ini = t.find('{').ok_or("a IA não devolveu JSON")?;
    let fim = t.rfind('}').ok_or("a IA devolveu um JSON incompleto")?;
    if fim < ini {
        return Err("a IA devolveu um JSON incompleto".into());
    }
    serde_json::from_str(&t[ini..=fim]).map_err(|e| format!("a IA devolveu um JSON inválido ({e})"))
}

/// Texto de um campo do JSON, aparado e limitado; vazio se não existir ou não for texto.
pub fn campo(v: &Value, nome: &str, max: usize) -> String {
    v.get(nome).and_then(Value::as_str).map(|s| corta(s, max)).unwrap_or_default()
}

#[cfg(test)]
mod testes {
    use super::*;

    #[test]
    fn corta_conta_caracteres() {
        assert_eq!(corta("  ação rápida  ", 4), "ação");
        assert_eq!(corta("abc", 10), "abc");
    }

    #[test]
    fn extrai_json_com_cerca_e_texto() {
        let v = extrai_json("Claro!\n```json\n{\"a\": 1, \"b\": {\"c\": \"}\"}}\n```\nPronto.").unwrap();
        assert_eq!(v["a"], 1);
        assert_eq!(v["b"]["c"], "}");
    }

    #[test]
    fn extrai_json_erros() {
        assert!(extrai_json("sem json aqui").is_err());
        assert!(extrai_json("} antes {").is_err());
        assert!(extrai_json("{ quebrado").is_err());
        assert!(extrai_json("{ \"a\": }").is_err());
    }

    #[test]
    fn campo_ausente_ou_de_outro_tipo() {
        let v: Value = serde_json::json!({"a": "  oi ", "n": 3});
        assert_eq!(campo(&v, "a", 10), "oi");
        assert_eq!(campo(&v, "n", 10), "");
        assert_eq!(campo(&v, "x", 10), "");
    }
}
