package content

import "testing"

func TestLoadCastleQuestsReal(t *testing.T) {
	quests, err := LoadCastleQuests(release(t, "Common", "Settings", "CastleQuest.txt"))
	if err != nil {
		t.Skipf("CastleQuest.txt unavailable: %v", err)
	}
	if len(quests) != 1 {
		t.Fatalf("quests = %d, want 1", len(quests))
	}
	q := quests[0]
	// The castle blocks of NPCGener.txt (Zakum..Arqueiro_Zakum_) and the Zakum_Lord
	// as boss; the shipped 6058..6105 pointed outside the castle.
	if q.MobInitial != 1562 || q.MobEnd != 1607 || q.Boss != [2]int{4, 4} {
		t.Fatalf("mob range/boss = %d..%d %v", q.MobInitial, q.MobEnd, q.Boss)
	}
	if len(q.Prize) != 1 || q.Prize[0].Index != 5338 || !q.PartyPrize || q.QuestTime != 300 {
		t.Fatalf("prize/party/time = %+v/%v/%d", q.Prize, q.PartyPrize, q.QuestTime)
	}
}
