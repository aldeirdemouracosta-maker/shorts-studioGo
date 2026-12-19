//! Conector de IA do Estúdio de curtas.
//!
//! O app em Go chama este programa com um pedido em JSON na entrada padrão e lê a resposta em JSON
//! na saída padrão. As chaves de API ficam só no arquivo de configuração (ou em variáveis de ambiente)
//! e nunca passam pelo Go nem aparecem nas respostas.

pub mod acoes;
pub mod config;
pub mod provedores;
pub mod util;
