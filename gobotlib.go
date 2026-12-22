// Package gobotlib é uma biblioteca para chatbots conversacionais: formulários
// coletados em várias mensagens, motores programado, guiado, agente e híbrido,
// camada de decisão com modelos de decisão tipados e um runtime assíncrono
// opcional (pacote runtime).
//
// A lib só usa a biblioteca padrão, não lê ambiente, não sobe servidores e só
// inicia goroutines dentro de Run(ctx). Canais, armazenamento e modelos são
// plugados por portas, implementadas por adaptadores.
package gobotlib
