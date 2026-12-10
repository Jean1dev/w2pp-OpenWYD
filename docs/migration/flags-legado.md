# Flags do legado que o port assume (#467)

> Para cada chave de compilação/execução do TMSrv legado: onde ela nasce, que valor o
> tm-server Go assume (constante, flag de boot ou config do portal) e o efeito que um teste
> consegue observar. Serve para fixar os resultados esperados dos roteiros de teste.
> Todas as referências são `arquivo:linha` no commit em que este documento entrou;
> `Server.cpp`, `MobKilled.cpp` etc. ficam em `Source/Code/TMSrv/`, e os arquivos Go em
> `tmserver/`.

## Como o legado carrega as chaves

- **Defaults globais** em `Server.cpp:50-51` e `:617-690`.
- **`Release/TMsrv/run/gameconfig.txt`** (lido por `ReadConfig`, `Server.cpp:1111-1465`) sobrescreve a maior
  parte deles no boot. Valores do arquivo de referência:
  `double 200`, `deadpoint 1`, `dungeonevent 1`, `statsapphire 30`, `freeexp 35`,
  `partybonus 100`, `partydif 200`, `kefrastatus 156`, `GTorreHour 22`, `RVRHour 23`,
  `DropItem 0`, `maxNightmare 3`; a tabela `Treasure Settings` está toda zerada.
  Obs.: o leitor troca as colunas 2 e 3 (`DUNGEONEVENT = value[1]`, `DEADPOINT = value[2]`,
  `Server.cpp:1223-1224`); como as duas valem 1 no arquivo, o efeito é nulo.
- **`TESTSERVER` e `LOCALSERVER`** não vêm de arquivo: viram 1 quando o `DBServerAddress` é
  `127.0.0.1` (`Server.cpp:4039-4043`). Uma instalação legada local, portanto, roda com os dois
  ligados: ao comparar com ela, desconte os efeitos das linhas desses flags.
- **`#define PKDrop`** é de compilação e está comentado (`Basedef.h:89`).
- **`NewbieEventServer` e `CastleServer`** são recalculados a cada 2 minutos
  (`ProcessSecMinTimer.cpp:2540-2579`).

## O que o port assume

O port não tem gameconfig.txt. O que ele faz configurável está no `main.go`
(`tmserver/cmd/tmserver/main.go:112-117`) e, para os dois eventos de EXP, no portal: a config de
eventos do mundo (`worldcfg`) sobrescreve `DoubleMode`/`NewbieEvent` a cada recarga
(`internal/handler/worldevent.go:82-85`). O resto está fixo no código ou não foi portado.

| Chave | Legado: definição / default / gameconfig | Port Go: valor efetivo | Efeito observável no jogo |
|---|---|---|---|
| `TESTSERVER` | `Server.cpp:689` = 0; vira 1 com DB em `127.0.0.1` (`:4039-4040`) | **0** (não existe no Go) | Perda de EXP na morte sem os divisores de teste: PvP `÷6` (`MobKilled.cpp:3101-3105`; o TESTSERVER usaria `÷3` e mais `÷4` em `:3235-3236`), morte para mob sem divisor (o TESTSERVER usaria `÷4`). Drop sem o `droprate /= 2` (`:2820-2821`). Go: `internal/handler/pvpkilled.go:183` (`÷6`), `internal/handler/death_exp.go:7-55` (sem divisor). |
| `LOCALSERVER` | `Server.cpp:690` = 0; vira 1 com DB em `127.0.0.1` (`:4042-4043`) | **0** (só citado em comentário, `internal/handler/newbie.go:23`) | Composições usam a chance real (o legado local passa sempre, `_MSG_CombineItem*.cpp`); drop sem `÷100` (`MobKilled.cpp:2823-2824`). |
| `NewbieEventServer` | `Server.cpp:617` = 0; ligado a cada 2 min no canal do dia ou sempre com `LOCALSERVER` (`ProcessSecMinTimer.cpp:2542-2560`) | **`-newbie-event` / `W2PP_NEWBIE_EVENT`, default `false`**; o portal sobrescreve (`worldevent.go:85`) | Com `false`: EXP de kill `−15%` e sem o `+25%` dos abaixo de 100 (`internal/level/expreward.go:58-71`); mobs nascem com HP cheio (com `true`, abaixo de 120 nascem com 3/4, `internal/world/worldevent.go:44-50`); Torre de Guerra não abre (`internal/handler/towerwar.go:20`). **Não portados** (`newbie.go:18-35`): perda de EXP e de PK na morte continuam mesmo com o evento ligado (legado as tira, `MobKilled.cpp:3248,3278,3316`); autovenda funciona sempre (legado com 0 recusa com "Recomendado somente no servidor novato", `_MSG_SendAutoTrade.cpp:46-50`); PvP/modo PK não são desligados com o evento ligado (`_MSG_Attack.cpp:405`, `_MSG_PKMode.cpp:46`). |
| `DOUBLEMODE` | `Server.cpp:620` = 0; **gameconfig `double 200` → ligado** (`:1222`) | **`-double-exp` / `W2PP_DOUBLE_EXP`, default `false`**; o portal sobrescreve (`worldevent.go:84`) | EXP de kill `×2` quando ligado (`expreward.go:61-63`, e os equivalentes em `level/water_exp.go:51`, `level/nightmare.go:57`). Por default o port paga **metade** do que o legado de referência pagaria. Não vale no campo de treino (`expreward.go:78-95`). O `Exp ×2` de `_MSG_Attack.cpp:1730` é variável local morta, sem efeito. |
| `KefraLive` (para referência) | `Server.cpp:705` = 0; gameconfig `kefrastatus 156` → não zero | `-kefra-live`, default `false`; o ciclo persistido prevalece (`main.go:117`) | `false` (Kefra vivo, cidade fechada) corta a EXP de kill pela metade (`expreward.go:64-66`). |
| `PARTYBONUS` | `Server.cpp:630` = 100; gameconfig `partybonus 100` (limitado a 50..200, `:1272-1276`) | **não modelado**: kill comum dá EXP solo só ao matador (`internal/handler/mobkilled.go:256-268`, `level/expreward.go:50-52`) | Legado: `NumMob = g_EmptyMob + membros + PARTYBONUS − 100` (`MobKilled.cpp:420-427`), com 100 = sem bônus, e a EXP é repartida no grupo. No port, membros do grupo **não** recebem EXP do kill de outro membro no campo (Água e Pesadelo têm repartição própria). |
| `FREEEXP` | `Server.cpp:50` = 35; gameconfig `freeexp 35` | **35** fixo: `internal/handler/death_exp.go:9`, `internal/handler/newbiequest.go:23` | Mortal abaixo do nível 35 não perde EXP ao morrer para mob; quest do novato só para mortal abaixo de 35. **Divergências:** PvP desconta EXP mesmo abaixo de 35 (`pvpkilled.go:115`; o legado isenta em `MobKilled.cpp:3248,3265`); o recall/restart de um mortal abaixo de 35 vai para a última cidade (`internal/handler/character.go:734-738`), e não para o ponto de novato de Armia (`Server.cpp:8522-8526`, `ProcessDBMessage.cpp:918-922`). As travas de billing (`_MSG_CharacterLogin.cpp:31-69`) não foram portadas (`character.go:124`). |
| `DEADPOINT` | `Server.cpp:622` = 1; gameconfig `deadpoint 1` | **sem equivalente**: a perda é descontada na hora (`pvpkilled.go:52-55`, `internal/handler/mobai.go:731-739`) | Legado: a perda vai para `extra.Hold` (dívida paga pelas próximas EXP ganhas), e o `MOB.Exp` não cai (`MobKilled.cpp:3250-3262`). Port: o `Exp` cai na hora e a mensagem é "Voce perdeu N pontos de experiencia". Valor da perda (legado e port): `(próx. nível − nível atual) / divisor por faixa` (20 … 100), teto de 150000, `×3` com PK 11..25, senão `×5`. Na morte para mob, teto de 30000 (`death_exp.go:46-53`). Na morte em PvP, `÷6`, **sem** o teto de 30000 do legado (`MobKilled.cpp:3241-3242`, ainda não aplicado em `pvpkilled.go:143-184`). Morte para mob dentro de cidade/arena: o legado não tira EXP (`MobKilled.cpp:3137`); o port tira (`mobai.go:731`). |
| `PARTY_DIF` | `Server.cpp:51` = 200; gameconfig `partydif 200` | **100** (`internal/handler/party.go:12`, marcado UNVERIFIED) | Convite/aceite de grupo entre tiers diferentes (mortal × arch etc.) exige diferença de nível `< 100` no port, contra `< 200` no legado (`_MSG_SendReqParty.cpp:72`, `_MSG_AcceptParty.cpp:96`). Mesmo tier (ex.: dois mortais) e nível ≥ 1000 entram em qualquer diferença nos dois. |
| `StatSapphire` | `Server.cpp:623` = 30; gameconfig `statsapphire 30` | **30** fixo (`internal/handler/mestrehab.go:17`) | O Mestre de Habilidade cobra 30 Safiras (ou 1 Retorno da Habilidade) para redistribuir os pontos (`_MSG_Quest.cpp:1750-1803`). |
| `isDropItem` | `Server.cpp:686` = 0; gameconfig `DropItem 0` (`:1460`) | **`-drop-item` / `W2PP_DROP_ITEM`, default `false`** (`main.go:138`; gate em `internal/handler/item.go:62`, #487) | Com `false` (igual ao legado de referência): `MSG_DropItem` é ignorado depois das travas (troca, autovenda com "Não é possível durante a auto venda.", coordenada só logada) e o item fica no inventário, sem `CNFDropItem` (`_MSG_DropItem.cpp:25-53`). Com `true`: o item vai para o chão (exceto a lista negra `item.go:19-25`). Itens que o servidor põe no chão continuam podendo ser pegos (`GetItem`). |
| `PKDrop` | `#define` comentado (`Basedef.h:89`) | **não portado**, de propósito (`pvpkilled.go:50-51`) | Ninguém perde itens ao morrer em PvP, nos dois. |
| `maxNightmare` | `Server.cpp:687` = 3; gameconfig `maxNightmare 3` | **`-max-nightmare` / `W2PP_MAX_NIGHTMARE`, default 3** (`main.go:112`; `internal/handler/nightmare.go:155`) | 3 entradas contadas por mapa de Pesadelo e por ciclo. |
| `CastleServer` | `Server.cpp:618` = 0; `wDay == 0` em `ProcessSecMinTimer.cpp:2563-2574`, onde `BASE_GetWeekNumber()/7` só é 0 na 1ª semana de 1970: **na prática 0**; só o GM `noatum` liga (`imple.cpp:475`) | **não portado** (o cerco de Noatum não existe; `internal/worldevents/castle.go` é a quest Castle/Zakum) | Nenhuma guerra de castelo às 21h (`Server.cpp:6779`) em nenhum dos dois. |
| `CityTax` | estado por zona `g_pGuildZone[i].CityTax`, lido do `Guild.txt` (`CReadFiles.cpp:809-812`; fora de 0..20 vira 10); `Release/.../Guild.txt` traz `5 5 5 5 5` | **5 fixo** para autovenda (`internal/world/city.go:62`, usado em `internal/handler/autotrade.go:87`); **0** na loja de NPC (`internal/handler/shop.go:45,52,147`) | Autovenda: imposto de 5% só para preço ≥ 100000 (`autotrade.go:219-225`). Loja de NPC: o port **não** aplica imposto (o legado cobra `+5%` na compra, `_MSG_Buy.cpp:107-116`, paga `−5%` na venda, `_MSG_Sell.cpp:183-193`, e manda o Tax na lista, `SendFunc.cpp:1516`). O `/guildtax` grava `CityTax` na zona (`internal/handler/guild.go:353`), mas nem a autovenda nem a loja leem esse valor. |
| `g_pTreasure` | `Server.cpp:580` (`[8]`), zerado em `:3932`; tabela toda 0 no gameconfig | **zerado** (`Dispatcher.treasures`, `internal/handler/golddragon.go`); sem os comandos de GM `+trsource/+trtarget/+trrate` (`imple.cpp:857-918`) | Igual nos dois: a montagem do Mapa do Tesouro (788-793, `Server.cpp:9337`) e o encanto com os 7 cristais funcionam; a troca por tabela não casa nenhuma fonte (issue #459). |
| `GTorreHour` / `RvRHour` (para referência) | `Server.cpp:657` = 20 / `:654` = 22; gameconfig `22` / `23` | Torre: **20h fixo** (`internal/handler/dispatch.go:335`), só com `NewbieEvent`; RvR (guerra de reinos por horário, `Server.cpp:7167`): **não portada** | Com o default do port (`newbie-event` desligado), a Torre nunca abre. |

## Resumo para quem escreve teste

Num tm-server com os defaults (`-double-exp=false`, `-newbie-event=false`,
`-kefra-live=false`, sem override do portal):

- **EXP de kill** = base `× 0,5` (Kefra vivo) `× 0,85` (sem evento de novato), solo e sem dobro.
  O legado de referência (`double 200`, `kefrastatus 156`), num canal que não é o de novato, paga `× 2 × 0,85`, ou seja, 4× o port.
- **Morte para mob**: mortal < 35 não perde nada; os demais perdem na hora `min(30000, faixa × 5)`
  (PK 11..25: `× 3`).
- **Morte em PvP** fora de cidade/arena: perde `faixa × 5 ÷ 6`, sem o teto de 30000 e sem a isenção
  dos < 35. Dentro de cidade/arena: não perde EXP.
- **Grupo**: o kill comum não reparte EXP; convite entre tiers diferentes exige diferença < 100.
- **Soltar item no chão** funciona; **autovenda** funciona sempre, com imposto de 5% acima de
  100000; **loja de NPC** sem imposto.
- **Mestre de Habilidade**: 30 Safiras. **Pesadelo**: 3 entradas por ciclo.
