package handler

import (
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/protocol"
	"github.com/jeanluca/w2pp-openwyd/tmserver/internal/world"
)

// maxCoin is the 2-billion gold ceiling each vault enforces (handlers/
// lote2-loja-banco.md): both the character's MOB.Coin and the account's cargo
// coin are int32 and must never exceed this, or the client/server overflow.
const maxCoin = 2_000_000_000

// openCargo shows the account warehouse to the client: the cargo gold plus every
// occupied vault slot. Triggered by clicking the cargo-guard NPC (Merchant==2).
func (d *Dispatcher) openCargo(w *world.World, s *world.Session) {
	cargo := w.Cargo(s.AccountID)
	if cargo == nil {
		return
	}
	w.Send(s, protocol.MsgUpdateCargoCoin, protocol.EncodeUpdateCargoCoin(cargo.Coin))
	for slot := range cargo.Items {
		if cargo.Items[slot].Empty() {
			continue
		}
		w.Send(s, protocol.MsgSendItem, protocol.EncodeSendItemBody(world.ItemPlaceCargo, slot, itemToSel(cargo.Items[slot])))
	}
	d.log.Info("cargo opened", "conn", s.Conn, "account", s.AccountID, "coin", cargo.Coin)
}

// deposit handles _MSG_Deposit (0x0388): move gold from the character into the
// account-shared cargo. Mirror of withdraw. The two coin pools are distinct
// (character e.Coin vs account cargo.Coin); both keep the 2G ceiling.
func (d *Dispatcher) deposit(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e := w.Entity(s.Conn)
	if e == nil || e.HP <= 0 || s.Mode != world.UserPlay {
		w.AddCrackError(s, 10, 1)
		return
	}
	cargo := w.Cargo(s.AccountID)
	if cargo == nil {
		return // no vault loaded for this account
	}
	coin, ok := protocol.StandardParm(payload)
	if !ok || coin == 0 {
		return
	}
	// _MSG_Deposit.cpp:34-56: a negative amount or more than the character
	// carries gets _NN_Cant_Deposit_That_Much.
	if coin < 0 || coin > maxCoin || coin > e.Coin {
		d.sendClientMessage(w, s, cantDepositThatMuch)
		return
	}
	// _MSG_Deposit.cpp:38-53: a vault that would pass 2G gets the
	// _NN_Cant_get_more_than_2G panel, nothing moves.
	if int64(cargo.Coin)+int64(coin) > maxCoin {
		d.sendClientMessage(w, s, cantGetMoreThan2G)
		return
	}
	e.Coin -= coin
	cargo.Coin += coin
	d.log.Info("cargo deposit", "conn", s.Conn, "account", s.AccountID, "coin", coin, "cargo", cargo.Coin)
	d.echoCargoCoin(w, s, e, cargo.Coin, protocol.MsgDeposit, payload)
}

// withdraw handles _MSG_Withdraw (0x0387): move gold from the account-shared
// cargo back into the character. Mirror of deposit.
func (d *Dispatcher) withdraw(w *world.World, s *world.Session, _ protocol.Header, payload []byte) {
	e := w.Entity(s.Conn)
	if e == nil || e.HP <= 0 || s.Mode != world.UserPlay {
		w.AddCrackError(s, 10, 2)
		return
	}
	cargo := w.Cargo(s.AccountID)
	if cargo == nil {
		return
	}
	coin, ok := protocol.StandardParm(payload)
	if !ok || coin == 0 {
		return
	}
	// _MSG_Withdraw.cpp:34-55: a negative amount or more than the vault holds
	// gets _NN_Cant_Withdraw_That_Much.
	if coin < 0 || coin > maxCoin || coin > cargo.Coin {
		d.sendClientMessage(w, s, cantWithdrawThatMuch)
		return
	}
	// _MSG_Withdraw.cpp:38-52: a character that would pass 2G gets the
	// _NN_Cant_get_more_than_2G panel, nothing moves.
	if int64(e.Coin)+int64(coin) > maxCoin {
		d.sendClientMessage(w, s, cantGetMoreThan2G)
		return
	}
	e.Coin += coin
	cargo.Coin -= coin
	d.log.Info("cargo withdraw", "conn", s.Conn, "account", s.AccountID, "coin", coin, "cargo", cargo.Coin)
	d.echoCargoCoin(w, s, e, cargo.Coin, protocol.MsgWithdraw, payload)
}

// echoCargoCoin acks a deposit/withdraw: it echoes the original message (scene
// id) and refreshes both gold displays — the character gold (MSG_UpdateEtc, full
// SendEtc so it doesn't zero the client's ScoreBonus/Exp) and the account cargo
// gold (MSG_UpdateCargoCoin).
func (d *Dispatcher) echoCargoCoin(w *world.World, s *world.Session, e *world.Entity, cargoCoin int32, echo protocol.Type, payload []byte) {
	w.SendTo(s, protocol.Header{Type: echo, ID: protocol.IDScene}, payload)
	w.Send(s, protocol.MsgUpdateCargoCoin, protocol.EncodeUpdateCargoCoin(cargoCoin))
	d.sendEtc(w, s, e)
}
