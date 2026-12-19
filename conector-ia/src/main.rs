use conector_ia::acoes::{executa, Pedido};
use conector_ia::config::Config;
use std::io::{Read, Write};
use std::path::PathBuf;
use std::process::ExitCode;

const USO: &str = "uso: conector-ia --config <arquivo ia.json>   (pedido em JSON na entrada padrão, resposta em JSON na saída)";

fn main() -> ExitCode {
    let mut args = std::env::args().skip(1);
    let mut config: Option<PathBuf> = None;
    while let Some(a) = args.next() {
        match a.as_str() {
            "--config" => config = args.next().map(PathBuf::from),
            "--help" | "-h" => {
                println!("{USO}");
                return ExitCode::SUCCESS;
            }
            outro => {
                eprintln!("argumento desconhecido: {outro}\n{USO}");
                return ExitCode::from(2);
            }
        }
    }
    let Some(config) = config else {
        eprintln!("{USO}");
        return ExitCode::from(2);
    };

    let mut entrada = String::new();
    if std::io::stdin().take(1 << 20).read_to_string(&mut entrada).is_err() {
        eprintln!("não consegui ler o pedido");
        return ExitCode::from(2);
    }
    let resposta = match (serde_json::from_str::<Pedido>(&entrada), Config::carrega(&config)) {
        (Err(e), _) => serde_json::json!({ "ok": false, "erro": format!("pedido inválido: {e}") }),
        (_, Err(e)) => serde_json::json!({ "ok": false, "erro": e }),
        (Ok(pedido), Ok(cfg)) => executa(&cfg, &pedido),
    };
    let mut saida = std::io::stdout().lock();
    let _ = writeln!(saida, "{resposta}");
    ExitCode::SUCCESS
}
