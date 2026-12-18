package handler

import (
	"encoding/binary"
	"strings"

	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// Notice identifies a client-facing notification (the legacy _NN_*/_DN_* codes).
type Notice uint32

// Notification codes used by batch 1 (handlers/*.md). The numeric values are
// local identifiers, NOT the original notification numbers.
const (
	NoticeVersionMismatch     Notice = iota // _NN_Version_Not_Match_Rerun
	NoticeLoginNow                          // "Login now, wait a moment."
	Notice3WrongPass                        // _NN_3_Tims_Wrong_Pass
	NoticeBadPass                           // _MSG_DBAccountLoginFail_Pass
	NoticeNoAccount                         // _MSG_DBAccountLoginFail_Account
	NoticeBlocked                           // _MSG_DBAccountLoginFail_Block
	NoticeSelectCharacter                   // _NN_SelectCharacter
	NoticeDeletingWait                      // "Deleting Character. wait a moment."
	NoticeDBError                           // DB call failed
	NoticeCantDropHere                      // _NN_Cant_Drop_Here
	NoticeCantAutoTrade                     // _NN_CantWhenAutoTrade; obsolete since issue #491 (cantWhenAutoTrade text)
	NoticeNotConnected                      // whisper target offline
	NoticeDenyWhisper                       // whisper target blocked whispers
	NoticeBillingDenied                     // binServer denied entry (expired/blocked)
	NoticeCargoFull                         // a silver bar would exceed the 2G ceiling (cargo deposit/withdraw send cantGetMoreThan2G since issue #485)
	NoticeReqNotMet                         // equip requirement (level/attributes) not met
	NoticeCantEatMore                       // _NN_CantEatMore (a buff of this kind is already active)
	NoticeOtherClassSkill                   // _NN_Cant_Learn_Other_Class_Skill
	NoticeNotEnoughSkillPoint               // _NN_Not_Enough_Skill_Point
	NoticeOnlyOneEighthSkill                // _NN_Only_OneSkillLearn (8th skill is exclusive)
	NoticeLearnPrereq                       // _NN_Befor_LearnSkill (learn the tree's 7 first)
	NoticeAlreadyLearned                    // _NN_Already_Learned_It
	NoticeNotEnoughCoin                     // _DN_D_Cost (8th skill costs 50M gold)
	NoticeMaxPoint                          // _NN_Maximum_Point_Now / _200_Now (mastery cap)

	// Dust refine (_MSG_UseItem.cpp dust path; Language.h ids in the comments).
	NoticeOnlyToEquips   // _NN_Only_To_Equips (74): a dust only refines equipment
	NoticeCantRefineMore // _NN_Cant_Refine_More (75): at the cap, or EF_NOSANC
	NoticeFailToRefine   // _NN_Fail_To_Refine (76)
	NoticeRefineSuccess  // _NN_Refine_Success (176)
	NoticeIncubated      // _NN_INCUBATED (253): the egg hatched into its mount
	NoticeIncuWaitMore   // _NN_Incu_Wait_More (261): the egg's incubation timer
	NoticeMountLevel     // _NN_Mount_Level (263); obsolete since issue #545 (mountLevel text), kept so the iota codes below do not shift

	NoticeNoEmptySlot // _NN_NoEmptySlot
	NoticeMaxBag      // _NN_MAX_BAG: both Bolsa do Andarilho slots are already active

	NoticeNoKey // _NN_No_Key; obsolete since issue #557 (noKey text), kept so the iota codes below do not shift

	// Duel codes (issue #118). Obsolete since issue #424: the duel now sends the
	// legacy Language.txt texts (battleInProgress, duelWinBy, duelDraw) and has no
	// city restriction, so nothing sends these. Kept so the iota codes below them
	// — which the client and the handler tests match on — do not shift.
	NoticeDuelBattleInProgress
	NoticeDuelWin
	NoticeDuelLose
	NoticeDuelDraw
	NoticeDuelInCity

	// NoticeCantUseHere (_NN_Cant_Use_That_Here) is sent for consumables whose
	// real _MSG_UseItem.cpp behavior depends on data absent from this repo, and
	// for Gema Estelar / Portal Scroll zone gates (issues #135 and #140).
	NoticeCantUseHere

	// Gema Estelar / Portal Scroll (_MSG_UseItem.cpp Vol 12/13, issue #140).
	NoticeSetWarp // _NN_Set_Warp (186): warp save-point recorded

	// NoticeReinoCapeRequired was the /reino cape gate (issue #127). Obsolete since
	// issue #208: /reino now routes every cape to a destination instead of refusing
	// kingdom capes, so nothing sends this code. Kept so the iota codes below it —
	// which the client and the handler tests match on — do not shift.
	NoticeReinoCapeRequired

	// Personal shop / autotrade (issue #115, _MSG_SendAutoTrade.cpp / _MSG_ReqBuy.cpp).
	// Since issue #491 the shop itself sends the Language.txt texts (onlyVillage,
	// notEnoughMoney, cantGetMoreThan2G, noSpaceToTrade, itemSold) instead; the
	// codes stay so the iota values below them do not shift, and some are still
	// used by other systems (quest rewards, Sub-Celestial).
	NoticeOnlyVillage    // _NN_OnlyVillage: a shop can only open inside a village
	NoticeNotEnoughMoney // _NN_Not_Enough_Money: buyer can't afford the item
	NoticeCantGetMore2G  // _NN_Cant_get_more_than_2G: seller would exceed the 2G cap
	NoticeNoSpaceToTrade // _NN_You_Have_No_Space_To_Trade; obsolete since WebClient issue #46 (PutItem sends the noSpaceToTrade text)
	NoticeItemSold       // _NN_ItemSold: an item left the seller's shop

	// NoticeAlreadyDone (_NN_Youve_Done_It_Already) — a one-shot quest hand-in
	// (e.g. CAPAVERDE_TRADE) was already completed.
	NoticeAlreadyDone
)

// notify sends a client notification.
//
// UNVERIFIED: the exact wire format of the _NN_*/_DN_* notifications is not yet
// captured. As a placeholder we send MSG_MessageBoxOk carrying the 4-byte notice
// code; the real format (notification id / Language.txt string) is pinned once a
// capture exists (parity-tests.md §5). Handler tests assert the Type + code, not
// the final byte layout.
func (d *Dispatcher) notify(w *world.World, s *world.Session, n Notice) {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], uint32(n))
	w.Send(s, protocol.MsgMessageBoxOk, b[:])
}

// sendClientMessage mirrors the legacy SendClientMessage (SendFunc.cpp:27-43): a
// MSG_MessagePanel with HEADER.ID 0. The 7662 client only handles a message
// panel whose ID is 0 (TMScene.cpp:1371); w.Send stamps the session's own conn,
// which the client drops.
func (d *Dispatcher) sendClientMessage(w *world.World, s *world.Session, text string) {
	w.SendTo(s, protocol.Header{Type: protocol.MsgMessagePanel}, protocol.EncodeMessagePanelBody(text))
}

// Legacy refusal panels (Release/TMsrv/run/Language.txt), in the table's
// Windows-1252 bytes like the rest of the legacy string table.
const (
	cantDepositThatMuch  = "Esta quantia n\xe3o pode ser armazenada."      // _NN_Cant_Deposit_That_Much (44)
	cantWithdrawThatMuch = "Esta quantia n\xe3o pode ser retirada."        // _NN_Cant_Withdraw_That_Much (45)
	notEnoughMoney       = "N\xe3o possui gold suficiente."                // _NN_Not_Enough_Money (113)
	onlyMerchantSells    = "Pode comprar itens apenas do mercador."        // _NN_Only_Merchant_Sells (112)
	onlyMerchantBuyYours = "Poss\xedvel vender somente para comerciantes." // _NN_Only_Merchant_Buy_Yours (116)
	cantSellPotion       = "Po\xe7\xf5es n\xe3o podem ser vendidas."       // _NN_Cant_Sell_Potion (167)

	cantWithArmor = "No momento voc\xea n\xe3o pode equipar arma e armadura." // _NN_Cant_with_armor (205)

	cantWhenAutoTrade = "N\xe3o \xe9 possi\xedvel durante a auto venda." // _NN_CantWhenAutoTrade (170), typo as in the table

	newbieZone = "Somente n\xedvel 35 ou inferior pode entrar no campo de treinamento." // _NN_Newbie_zone (46)

	// someoneIsOnQuest has no format verb: the legacy sprintf passes the
	// occupant's name and count (_MSG_UseItem.cpp:1771) but they never print.
	someoneIsOnQuest = "Outros jogadores j\xe1 est\xe3o realizando esta quest." // _NN_Someone_is_on_quest (295)

	onlyByWaterScroll = "Requer o uso do Pergaminho da \xc1gua para entrar na Zona Elemental." // _NN_Only_By_Water_Scroll (228)

	cantMoveItem = "Este item n\xe3o pode ser movimentado." // _NN_Cant_MoveItem (379)

	noKey = "Voc\xea n\xe3o possui uma chave." // _NN_No_Key (79)

	// zakumQuestBy takes the running castle leader's name and the count of
	// registered party members (CCastleZakum.cpp:115-124).
	zakumQuestBy = "Agora %s e %d est\xe3o progredindo na quest." // _SD_Zakum_Quest_by_S_N (222)

	// castleQuestKilled takes the killer's name (CCastleZakum.cpp:218).
	castleQuestKilled = "%s derrotou Boss da Quest 2 Castelos.." // _SN_CastleQuest_Killed (163)
	getExp            = "*** EXP + %d ***"                       // _NS_GETEXP (473)
	receiveGold       = "Voc\xea recebeu %d Gold."               // _DN_receive_D_gold (294)

	cantUseThatHere    = "N\xe3o est\xe1 dispon\xedvel nesta \xe1rea." // _NN_Cant_Use_That_Here (96)
	onlyGuildMasterCan = "Uso restrito ao Mestre de Guilda."           // _NN_Only_Guild_Master_Can (144)
	partyLeaderOnly    = "Uso restrito ao l\xedder do grupo."          // _NN_Party_Leader_Only (229)
	nightLimited       = "H\xe1 muitos jogadores."                     // _NN_Night_Limited (349)

	// nightmareNoEntries is a literal in _MSG_UseItem.cpp:2792, not a table entry.
	nightmareNoEntries = "Entrada n\xe3o permitida. Cheque sua quantidade de entradas com o comando /nt" //nolint:misspell // Portuguese legacy text
)

// Personal shop (autotrade) texts (Language.txt, Windows-1252), sent through
// sendClientMessage like _MSG_SendAutoTrade.cpp / _MSG_ReqBuy.cpp do. The
// cantWhenAutoTrade (170) is declared above, with the DropItem texts. The
// shop's _NN_OnlyVillage is onlyVillage (healer.go).
const (
	noSpaceToTrade    = "N\xe3o h\xe1 espa\xe7o no invent\xe1rio para realizar transa\xe7\xf5es." // _NN_You_Have_No_Space_To_Trade (86)
	itemSold          = "O item foi vendido."                                                     // _NN_ItemSold (171)
	cantGetMoreThan2G = "N\xe3o \xe9 poss\xedvel armazenar mais que 2 bilh\xf5es de Gold."        // _NN_Cant_get_more_than_2G (273)
)

// PvP and duel texts (Language.txt, Windows-1252), sent through
// sendClientMessage like the legacy SendClientMessage/SendNoticeArea calls.
const (
	inArenaNoExpLoss = "Na arena n\xe3o h\xe1 perda de EXP."                       // _NN_In_Arena_No_Exp_Loss (143)
	denyWhisper      = "N\xe3o \xe9 poss\xedvel sussurrar para este jogador."      // _NN_Deny_Whisper (165)
	battleInProgress = "H\xe1 uma partida em progresso."                           // _NN_Battle_In_Progress (193)
	battleStarted    = "Batalha entre %s e %s foi iniciada."                       // _NN_Battle_Started (194)
	duelWinBy        = "%s \xe9 o vencedor, %s \xe9 o perdedor desta partida."     // _SS_S_WinBy_S (196)
	duelDraw         = "Este jogo com %s e %s finalizou em empate."                // _SS_S_S_Draw (197)
	pkPointMinus     = "Seu ponto caos \xe9 %d (Menos_%d)."                        // _DD_PKPointMinus (208)
	cantKillUser     = "Voc\xea n\xe3o pode mais derrotar jogadores. (Atual : %d)" // _DN_CantKillUser (209)
	cantTradePKMode  = "A troca n\xe3o fica dispon\xedvel com o modo PK ativado."  // _NN_Cant_trade_pkmode (331)
)

// cstr trims a fixed-size NUL/space-padded C char array to a Go string.
func cstr(b []byte) string {
	if i := indexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return strings.TrimRight(string(b), " ")
}

func indexByte(b []byte, c byte) int {
	for i := range b {
		if b[i] == c {
			return i
		}
	}
	return -1
}
