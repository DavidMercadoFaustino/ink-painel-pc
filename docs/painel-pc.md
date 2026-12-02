# Desk Buddy — versão modificada (painel do PC)

> **Esta é uma versão modificada (fork) do [Desk Buddy](https://github.com/deskbuddy-app/desk-buddy).**
> Não é a versão oficial e não é mantida nem endossada pelos autores originais.
> Baseada no Desk Buddy **1.3** (commit `7245f1a` do repositório original), sob a mesma [licença MIT](../LICENSE).
> Problemas desta versão devem ser tratados aqui, não no repositório original.

O Desk Buddy original transforma um Kindle com jailbreak num painel de mesa (tarefas, agenda, clima,
música, relógio). Esta versão acrescenta uma aba **PC** inspirada no [PhoneBox](https://github.com/ersinkoc/phonebox),
pensada para um PC com Windows.

## O que foi acrescentado

A barra do Kindle ganha o botão **PC** (ícone de monitor), com três páginas no topo: **Sistema · IA · Tempo**.
Deslizar com dois dedos passa pelas três; o botão volta para a última página aberta.

### Sistema

| Bloco | O que mostra | De onde vem (no PC) |
|---|---|---|
| Sistema | CPU, RAM, GPU (e VRAM), disco, mini-gráficos dos últimos 5 min, rede, bateria, tempo ligado | Chamadas nativas do Windows (`GetSystemTimes`, `GlobalMemoryStatusEx`, `GetDiskFreeSpaceEx`, `GetSystemPowerStatus`) e contadores de desempenho (PDH: *GPU Engine*, *GPU Adapter Memory*, *Network Interface*) |
| Processos | Os 6 programas que mais usam CPU, agrupados por nome, com memória | Toolhelp + `GetProcessTimes` / `GetProcessMemoryInfo` |
| Cotas de IA | Claude Code (sessão de 5 h, semanal, por modelo) e Codex (5 h, semanal), com quando reiniciam | Claude: o login do próprio Claude Code (`~/.claude/.credentials.json` ou o Gerenciador de Credenciais do Windows, só leitura) consultando `api.anthropic.com/api/oauth/usage` a cada 5 min. Codex: os registros locais em `~/.codex/sessions` (sem rede) |
| GitHub | PRs esperando sua revisão, notificações, seus PRs com o estado do CI | GitHub CLI (`gh`), se instalado e com login, a cada 3 min |

Com a página aberta, os números atualizam a cada ~5 s; fora dela, uma vez por minuto.

### IA

As sessões do **Claude Code** abertas no PC: as que **esperam você** primeiro, em destaque (pedindo
permissão, com uma pergunta, com um plano para aprovar), depois as que estão trabalhando e as que
terminaram. Um ponto no botão PC (visível de qualquer aba) avisa quando uma sessão espera você, e o
Kindle acorda na hora. As cotas aparecem ao lado.

Fonte: os arquivos de status que o próprio Claude Code grava em `~/.claude/sessions/<pid>.json`.
Das conversas, só o **título** é lido (registros `custom-title` / `ai-title` do fim do transcript);
nenhum prompt, resposta ou comando sai do PC. A configuração do Claude Code não é alterada.

### Tempo

Tempo de tela do PC: o total de hoje comparado com ontem e com a média dos 6 dias anteriores, o
app em uso agora, as horas do dia, os últimos 7 dias e os apps mais usados hoje.

Fonte: o [StayFree](https://stayfreeapps.com) instalado no PC (versão da Microsoft Store ou comum),
que guarda o uso em `usage.db` (SQLite). A cada minuto o Desk Buddy **copia** o banco e o log para
uma pasta temporária e lê a cópia — os arquivos do StayFree nunca são abertos diretamente. Só o
resumo (minutos por dia, por hora e por app) vai para o servidor.

### Abrir pelo KOReader

Plugin do KOReader em `kindle/koreader/deskbuddy.koplugin` (copie para `koreader/plugins/` no
Kindle). Ele aparece em **Ferramentas › Mais ferramentas › Desk Buddy** e como a ação
**Abrir Desk Buddy** no gerenciador de gestos e no menu rápido.

Como funciona:
- o plugin solta o touchscreen (o KOReader o "agarra" com `EVIOCGRAB`), roda
  `/mnt/us/desk/run.sh --koreader` e espera;
- nesse modo o `run.sh` anota quais processos da interface do Kindle estavam pausados, pausa todos
  enquanto o Desk Buddy roda e, na saída, deixa cada um como estava — sem acordar a interface da
  Amazon nem mandar para a tela inicial;
- o app (com `DESK_HOST=koreader`) não mexe na interface do Kindle e o menu mostra
  **Back to KOReader**;
- ao sair do Desk Buddy (botão liga/desliga, segurar o relógio 3 s ou o menu), o plugin pega o
  touchscreen de volta e redesenha a tela inteira: você volta para onde estava no KOReader.

Aberto pela biblioteca do Kindle, o Desk Buddy continua funcionando como antes.

## Privacidade

- Tudo continua local: PC → servidor do Desk Buddy no próprio PC → Kindle na rede de casa.
- O token do Claude Code só é enviado para `api.anthropic.com`; nunca para o servidor do Desk Buddy.
- Nada é gravado em configurações do Claude Code, do Codex, do GitHub CLI ou do StayFree.
- Atenção: no modo local, o servidor do Desk Buddy fala HTTP sem criptografia na rede (protegido por
  uma chave), como no original. Nomes de processos, títulos de PRs e de sessões passam por ele.

## Onde está o código

| Parte | Arquivos |
|---|---|
| Kindle (Go) | `kindle/desk/pcview.go` (página Sistema e seletor), `iaview.go`, `tempoview.go`; ajustes em `api.go`, `main.go`, `ui.go`; modo KOReader em `device.go` e `kindle-files/run.sh` |
| KOReader (Lua) | `kindle/koreader/deskbuddy.koplugin` |
| Windows (Go) | `windows/pcstats.go`, `pcstats_windows.go`, `pcstats_other.go` (sistema, processos, cotas, GitHub), `credman_windows.go` (login do Claude no Gerenciador de Credenciais), `claudesessions*.go` (sessões), `screentime.go` (StayFree); testes em `*_test.go` |
| Servidor (JS) | `worker/src/index.js`: `POST /api/pc/stats`, `POST /api/claude/sessions`; `/api/desk` devolve `pc`, `sessions` e `sessions_at` |

Nova dependência no app do Windows: [`github.com/ncruces/go-sqlite3`](https://github.com/ncruces/go-sqlite3)
(SQLite sem cgo), para ler o banco do StayFree. Ela aumenta o executável de ~13 MB para ~22 MB.

### Endpoints novos

- `POST /api/pc/stats` — o retrato do PC (`sys`, `procs`, `ai`, `gh`, `screen`). Guarda só o último;
  não "acorda" os Kindles. Responde `{"fast": true}` enquanto um Kindle mostra a página Sistema
  (`GET /api/desk?pc=1` nos últimos 30 s), para o PC enviar a cada 5 s.
- `POST /api/claude/sessions` — a lista de sessões do Claude Code. Acorda os Kindles só quando a
  lista muda e mantém em dia o cartão `claude` do original.

## Versões

| App | Versão | Observação |
|---|---|---|
| Windows | 1.3.3 | `const version` em `windows/main.go` |
| Kindle | patch notes em `kindle/desk/patchnotes.json` | atualizado pelo servidor do PC (botão **Update** no Kindle) |

**Não use o "Update Desk Buddy" do app do Windows**: ele instala a versão oficial do GitHub e apaga a
aba PC. Para incorporar novidades do original, faça merge do repositório original neste fork e gere
os executáveis de novo.

## Como gerar

Igual ao original ([docs/building.md](building.md)), com Go 1.26 para o Windows:

```sh
# Kindle (ARM)
cd kindle/desk && CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags "-s -w" -o dist/desk/desk .
# Windows
cd windows && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H=windowsgui" -o "Desk Buddy.exe" .
# Servidor local (Bun)
cd worker && bun build local/server.js --compile --minify --target=bun-windows-x64 --outfile desk-buddy-server.exe
```

Para o Kindle se atualizar, o binário vai em `worker/public/kindle/desk-<sha256>.bin` e
`worker/src/release.json` aponta para ele (o `kindle/desk/release.sh` original faz isso) **antes** de
compilar o servidor, que embute esse arquivo.

## Testes

```sh
cd windows && go test .          # leitores de cotas, GitHub, login, sessões, StayFree
cd kindle/desk && go test .
```

`TestCheckGitHub` (Windows) e `TestBundledCerts` (Kindle) já falhavam no original fora do Windows /
sem internet. `TestReadScreenTimeRealDB` só roda com `STAYFREE_TEST_DB=<cópia do usage.db>`.

## Créditos

- [Desk Buddy](https://github.com/deskbuddy-app/desk-buddy), de deskbuddy-app (MantasEitk) e colaboradores — o projeto original (MIT).
- [PhoneBox](https://github.com/ersinkoc/phonebox), de ersinkoc — referência para os blocos de sistema,
  cotas e sessões (MIT). Nenhum código foi copiado; as ideias e os formatos de arquivo lidos foram.
- [claude-code-usage-taskbar](https://github.com/groovg/claude-code-usage-taskbar) — referência para o
  login do Claude Code no Gerenciador de Credenciais do Windows.
