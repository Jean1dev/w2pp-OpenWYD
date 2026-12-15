# Quirks do legado: o que o port faz hoje (#468)

> **Propósito:** deixar rastreável a decisão da issue
> [#468](https://github.com/Jean1dev/w2pp-OpenWYD/issues/468). Para cada um dos 25 bugs ou quirks
> do legado listados nela, este registro diz o que o tm-server Go faz **hoje** (main em `3aa2300d`,
> depois do #548). Também traz o PR que tratou o item e o resultado dos casos do
> `wyd-automation-tests` no Railway.
>
> **Decisão do dono (2026-12-15):** o comportamento do Go **hoje**, como descrito na coluna
> "Go hoje", vale para os 25 itens. O que reproduz continua reproduzindo, o que corrige continua
> corrigido, e os não implementados e os divergentes ficam como estão. Nos casos de teste ligados a
> esses itens, a referência passa a ser este registro, não o legado. Para rever um item, abra uma
> issue própria e anote a nova decisão na coluna "Decisão do dono", que segue vazia até lá.

## Legenda

**Go hoje** (categoria):

- **reproduz**: o port faz o mesmo que o legado, quirk incluído;
- **corrige**: o port faz o comportamento pretendido, não o bugado;
- **não implementado**: o sistema ou o ramo não existe no port;
- **diverge**: o port faz uma terceira coisa, nem o quirk nem a correção óbvia;
- **misto**: o item junta vários quirks, e o port trata cada um de um jeito.

**Casos**: ✅ passa contra o oráculo do legado; ❌ reprova; ⏸️ bloqueado por pré-condição;
"pendente" = ainda não roda no bot; "descartado" = não testável. As fontes são
`docs/quests/*.md` e `docs/quests/STATUS.md` do `wyd-automation-tests`, com a data da última
rodada registrada.

Os caminhos do Go são relativos à raiz do repositório. Os do legado são os da issue, em
`Source/Code/TMSrv/`.

## Resumo

| Categoria | Itens | Quantos |
|---|---|---:|
| reproduz | 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 17, 18, 19, 21 | 15 |
| corrige | 11, 13 | 2 |
| não implementado | 14, 23 | 2 |
| diverge | 15, 16, 22 | 3 |
| misto | 20 (corrige + reproduz + não implementado), 24 (reproduz + corrige), 25 (reproduz + não implementado) | 3 |

Dos 15 que reproduzem, 13 trazem um comentário no código que registra o quirk como escolha de
paridade. Os itens 5 e 7 reproduzem sem comentário: o 5 por ler o mesmo arquivo de NPC, e o 7
porque a constante descreve só o sorteio.

## Tabela

| # | Quirk do legado | Local no legado | Go hoje | PR | Casos (resultado) | Decisão do dono |
|---:|---|---|---|---|---|---|
| 1 | Precedência `sIndex - 2330 % 30`: toda montaria perde 4/h | `Server.cpp:4898-4903` | **reproduz.** `mountFeedPerHour = 4` para toda montaria. O código reproduz (comentado em `tmserver/internal/handler/regenmob_hourly.go:26-35`: "Fica o comportamento real (paridade), não a intenção") | #470 | MT-21, MT-26: fora do roteiro atual (`18-vida-montaria.md` não os traz; os ticks de montaria estão entre os pendentes de `36-gm-estado-global.md`) | ☐ reproduzir ☐ corrigir |
| 2 | Âmago no nível 120 cura sem ser consumido | `_MSG_UseItem.cpp:1600-1606` | **reproduz.** A cura (HP 20000, ração 100) vem antes do teto; no 120 o Âmago volta. O código reproduz (comentado em `tmserver/internal/handler/mount_items.go:177-179`, "exploit herdado"; ramo `mountUseCapped` em `:316-322`) | #472 | MT-12 ✅ (2026-12-07) | ☐ reproduzir ☐ corrigir |
| 3 | Ração e Âmago de Svadilfari/Sleipnir são itens mortos | `_MSG_UseItem.cpp:1494-1516,1563-1685` | **reproduz.** Svadilfari (27) e Sleipnir (28) são remapeados para a ração e o Âmago de outra espécie; os da própria espécie são recusados. O código reproduz (comentado em `tmserver/internal/handler/mount_items.go:67-70`, "Quirk herdado", e `:98-100`) | #472 | MT-11 ✅, MT-17 ✅ (2026-12-07) | ☐ reproduzir ☐ corrigir |
| 4 | Cura que falha apaga a montaria; a cura deixa ração 5 | `_MSG_Quest.cpp:171-236` | **reproduz.** O gold é cobrado; com vitalidade > 0 a montaria volta com HP 20 e ração 5, senão o slot 14 é zerado. O código reproduz (comentado em `tmserver/internal/handler/mountmaster.go:121-125`, "como no legado"; `:150-157`) | #471 | MT-25 ✅ (2026-12-07); MT-26 fora do roteiro atual | ☐ reproduzir ☐ corrigir |
| 5 | Perzen_Arcano entrega a mesma montaria do Normal | `Release/TMsrv/run/npc/Perzen*` | **reproduz** (sem comentário). A troca lê o prêmio do inventário do próprio NPC (`npc.Carry[1]`), carregado do mesmo arquivo de NPC: `tmserver/internal/handler/misc.go:1296-1303` | — | MT-29 ✅ (2026-12-06): a Esfera A vira 3987, não o Gullfaxi 3989 | ☐ reproduzir ☐ corrigir |
| 6 | Curandeiro com condição de distância redundante | `_MSG_Quest.cpp:2717-2748` | **reproduz.** `(X<2116 && X<2136) \|\| (Y<2123 && X<2100)`: na prática só `X < 2116` recusa. O código reproduz (comentado em `tmserver/internal/handler/healer.go:34-40`, "com o defeito mantido") | #471 | CU-03 ✅ (2026-12-07) | ☐ reproduzir ☐ corrigir |
| 7 | Guarda Real: quantidade 2 inalcançável | `_MSG_Quest.cpp:2688,2694` | **reproduz** (sem comentário de quirk). `_rd < 66` dá 1; o resto, 3; nunca 2: `tmserver/internal/handler/guardareal.go:30-35,67-70` | #526 | GR-01 ⏸️: a `Guarda_da_Sorte` não aparece para o cliente (#534) | ☐ reproduzir ☐ corrigir |
| 8 | Dragão Dourado lê `Rate[1]` pelo índice do slot | `_MSG_Quest.cpp:1516` | **reproduz.** O 2º limiar lê `treasures[slot].Rate[1]`. Diferença para slot ≥ 8: o legado lê memória além do array; o Go usa 0, e o 2º prêmio nunca sai. O código reproduz (comentado em `tmserver/internal/handler/golddragon.go:168-178`, "Quirk de paridade"). A tabela `g_pTreasure` vem vazia, e o port não tem `+trsource/+trrate` (`:126-133`) | #527 | DD-05 ⏸️: precisa de comandos de GM (wyd-automation-tests#36) | ☐ reproduzir ☐ corrigir |
| 9 | Dragão de Azran conta materiais por slot | `_MSG_Quest.cpp:1398-1469` | **reproduz.** 10 Bolas de Neve empilhadas num slot contam 1. O código reproduz (comentado em `tmserver/internal/handler/arzandragon.go:38-44`) | #528 | AZ-03 ✅ (2026-12-12/13, deploy `484ca66`) | ☐ reproduzir ☐ corrigir |
| 10 | Jeffi cobra 1M uma vez para qualquer número de lotes | `_MSG_Quest.cpp:576-600` | **reproduz.** Converte todos os lotes de Ori/Lac e cobra 1M uma vez. O código reproduz (comentado em `tmserver/internal/handler/circle.go:110`, "One 1,000,000 charge however many groups are made"; débito em `:122`) | #411 | JF-02 ✅ (2026-12-13) | ☐ reproduzir ☐ corrigir |
| 11 | Matcher do Tiny nunca casa (`!= 4 \|\| != 5`) | `GetFunc.cpp:271,277` | **corrige.** A trava de `EF_ITEMTYPE` foi omitida de propósito, e a receita do Tiny funciona. Comentado em `tmserver/internal/combine/match.go:86-88` (issue #292) | #293 | TN-01 descartado: no legado a receita é sempre inválida e nenhum item real tem `EF_ITEMTYPE` 4/5 (`29-composicoes.md`) | ☐ reproduzir ☐ corrigir |
| 12 | `rand()%1` sempre 0 (Ailyn; saída da Pista) | `_MSG_CombineItemAilyn.cpp:102`; `ProcessSecMinTimer.cpp:1183` (a issue cita `:1301`) | **reproduz** os dois. Ailyn: consome o sorteio para manter o LCG em ordem e usa sempre `InvenPos[0]` como destino (`tmserver/internal/handler/combine_variants.go:76-78`). Pista: a saída vai sempre para y 1701 (`tmserver/internal/handler/runequest.go:32-40`) | #293 (Ailyn), #372 (Pista) | AY-02 pendente: falta o opcode 0x03B5 no bot; PR-10 ✅ (saída em (3294,1701)) | ☐ reproduzir ☐ corrigir |
| 13 | Runa da +1 vai para o grupo errado; `Party[3]` fora do array na +3 | `ProcessSecMinTimer.cpp:1275,1373` | **corrige.** Comentado em `tmserver/internal/handler/runequest_kills.go:16-20` ("Fixed source bugs", sem mudar o fluxo do `rand()`): o prêmio do grupo 3 da Torre vai para o líder do grupo 3, e o ticket do grupo 2 do Sulrang vai para o grupo 2. Também corrige o `Party[1]` testado duas vezes na armadilha | #381 | PR-13 pendente: precisa de 3 grupos (`32-pista-runas.md`) | ☐ reproduzir ☐ corrigir |
| 14 | Aviso do Kefra usa `KefraKiller` = "LOCALSERVER" | `Server.cpp:706`; `MobKilled.cpp:1450-1512` | **não implementado.** A morte do chefe só marca o ciclo como derrotado (`tmserver/internal/handler/kefra_event.go:154-160`). Não há aviso `_SN_End_Khepra`, `+100` de fama da guilda nem a chuva de itens | — | KF-08 pendente: estado global do Kefra (`36-gm-estado-global.md`) | ☐ reproduzir ☐ corrigir |
| 15 | Compra ignora `CityTax` 30, venda aplica | `_MSG_Buy.cpp:107-121`; `_MSG_Sell.cpp:183` | **diverge.** A loja de NPC não aplica imposto nem na compra nem na venda, para qualquer taxa (`tmserver/internal/handler/shop.go:45,52,154`; ver `docs/migration/flags-legado.md`, linha `CityTax`) | — (documentado no #469) | SH-12 ⏸️: Armia sem dono e taxa 0 no Railway (2026-12-05) | ☐ reproduzir ☐ corrigir |
| 16 | Venda satura em 2G e apaga o item sem aviso | `_MSG_Sell.cpp:219` | **diverge.** A venda apaga o item e soma o preço sem teto: o gold passa de 2G (`tmserver/internal/handler/shop.go:213-221`, `e.Coin += sp`). Os outros caminhos de gold do port usam `maxCoin` (`cargo.go:11`) | — | SH-10 ❌ (2026-12-05): gold 2.000.004.000; o legado deixaria 2.000.000.000 | ☐ reproduzir ☐ corrigir |
| 17 | ×3 da capa 548/549 aplicado depois do teto de −9 | `MobKilled.cpp:3310-3325` | **reproduz.** O piso fica −27. O código reproduz (comentado em `tmserver/internal/handler/pvpkilled.go:216-230`, "the legacy multiplies by 3 AFTER the clamp") | #506 | PK-02 ✅ (reteste 2026-12-10) | ☐ reproduzir ☐ corrigir |
| 18 | `ClassMaster` usado como contador de grupo; `MAX_CLEVEL` vs `+1` | `MobKilled.cpp:412`; `_MSG_AcceptParty.cpp:93` | **reproduz** os dois. A EXP exige `ClassMaster` em `1..MAX_PARTY` (`tmserver/internal/handler/mobkilled.go:269-273`). O aceite soma `MAX_CLEVEL+1` ao líder e `MAX_CLEVEL` ao membro (`tmserver/internal/handler/party.go:63-69`, comentado). `partyDif` = 200 desde o #548 (`party.go:9-12`) | #502, #504, #548 | PT-06 ✅ (2026-12-10); PT-08 ❌ (2026-12-13), por `partyDif` 100 (#543, corrigida no #548; reteste pendente) | ☐ reproduzir ☐ corrigir |
| 19 | Mensagem "lv20" para um limite de 35 | `MobKilled.cpp:3265-3266` | **reproduz.** Manda o texto "Abaixo de nível 20" com a trava `FREEEXP` 35. O código reproduz (comentado em `tmserver/internal/handler/player_death.go:5-8`) | #508 | MO-01 ✅ (reteste 2026-12-10) | ☐ reproduzir ☐ corrigir |
| 20 | `/expulsar` capturado pelo ramo de saída; líder sai sem trava; Sub errado zerado | `_MSG_MessageWhisper.cpp:396-443,1198-1215` | **misto.** (a) `/expulsar <nome>` **corrige**: expulsa o membro (`tmserver/internal/handler/guild.go:313-337`, `chat.go:384-386`); `/expulsar` sem nome sai como no legado (`guild.go:299-300`). (b) Líder sai sem trava: **reproduz** (`guild.go:301-311`). (c) Sub errado: **não implementado**: o port não tem `Sub1/2/3`, cada sublíder é uma linha de `guild_member` | #153 | GU-01 ❌ (o Go expulsa o membro e o legado faz o líder sair); GU-03 ✅; GU-06 descartado (não observável) | ☐ reproduzir ☐ corrigir |
| 21 | Aliança nova cancela em vez de trocar; sublíder encerra guerra | `Server.cpp:8636-8692`; `_MSG_MessageWhisper.cpp:1217-1272` | **reproduz** os dois. O segundo pedido só cancela a aliança atual (`tmserver/internal/handler/guild_war.go:82-101`, comentado). `/fimguerra` e `/fimirma` aceitam qualquer cargo de guilda (`guild_war.go:197-221`, comentado) | #541 | AL-02 ✅ (depois do #541); GW-11 pendente: precisa de vários bots (`27-guerra-guilda.md`) | ☐ reproduzir ☐ corrigir |
| 22 | Quem perde o lance de desafio também paga 100 de fama | `Server.cpp:2863-2952` | **diverge.** O desafio é um lance em gold do personagem: um lance ≤ ao atual é recusado sem cobrar, o maior desconta o gold, e a fama não entra (`tmserver/internal/handler/guild.go:466-487`). O formato do pacote está marcado como pendente de captura (`:467`) | — | CT-05 pendente: fora do roteiro atual (zona/desafio em `36-gm-estado-global.md`) | ☐ reproduzir ☐ corrigir |
| 23 | `_NN_TP_DENY` só no estado 1 dos eventos | `_MSG_MessageWhisper.cpp:742-856` | **não implementado.** `/armia`, `/azran`, `/torre` etc. teleportam sempre: o port não lê o estado de RvR, Torre ou Castelo (`tmserver/internal/handler/chat.go:255-258,350-354`) | — | CS-05 pendente (`36-gm-estado-global.md`) | ☐ reproduzir ☐ corrigir |
| 24 | Panqueca de 7 dias soma 8; Chocolate lê `Affect[-1]` | `_MSG_UseItem.cpp:~2143,6035-6104` | **misto.** Panqueca: **reproduz**, 8/16/31 dias (`tmserver/internal/handler/item.go:1178-1186`, comentado: "the +1 grace"). Chocolate: **corrige**: sem slot livre, recusa com `NoticeCantEatMore` e não consome (`item.go:1448-1462`). Obs.: o Dano (affect 9) é gravado antes de checar o slot do Skill (15); se o 15 faltar, o 9 fica e o item volta | #15 (Panqueca), #150 (Chocolate) | UI-13 ✅, UI-14 ✅ (2026-12-05) | ☐ reproduzir ☐ corrigir |
| 25 | Cooldown de 20 h da Escritura comentado; prêmio da RvR comentado | `_MSG_UseItem.cpp:3291-3324`; `Server.cpp:7267-7286` | **misto.** Escritura: **reproduz** (sem cooldown; grava `LastNightmareUse`, mas não o lê, `tmserver/internal/handler/nightmare.go:231-241`). RvR: **não implementado**: a guerra de reinos não existe no port (`tmserver/internal/handler/gm_events.go:310-314`) | #356 (Escritura) | PS-11 ✅ (2026-12-05, `/nt` 0 → 13 → 26); RV-04 pendente | ☐ reproduzir ☐ corrigir |

## Como usar

1. O dono marca cada linha no PR deste documento ou na issue #468. Num item **misto**, vale
   marcar por parte (ex.: "20a corrigir, 20b reproduzir").
2. Cada **corrigir** que divergir do que o port já faz vira uma issue ou PR pequeno.
3. Cada **reproduzir** em que o port já diverge (itens 15, 16, 22, 20a e 24-Chocolate) também vira
   issue, porque o port precisa voltar ao legado.
4. Depois de cada mudança, o caso correspondente roda de novo no `wyd-automation-tests`
   (`npm run quest -- <n> --case <id>`). O resultado esperado do caso passa a seguir a decisão, e
   não mais o legado puro.
