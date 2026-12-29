package game

import (
	"cmp"
	"context"
	"slices"
)

// Monster encounters are the PvE heart of the D&D layer — and, unlike the level-up
// PvP battle, they work with a single player. On some ticks a wandering idler runs
// into a level-scaled monster and a quick d20 fight resolves: attacker rolls
// d20 + attack vs the defender's AC, hits deal damage, repeat until one drops.
// Win → time toward the next level, gold, a kill, maybe loot. Lose → bloodied or
// downed.

const (
	monsterOdds = 5  // ~1-in-N chance a monster appears each tick, for a random idler or for each hero (see OwnLuck)
	bossOdds    = 14 // once a monster appears, ~1-in-N chance it's a boss (if one is eligible)
	bossKills   = 3  // a boss counts as several kills toward renown/titles
)

// monster is one bestiary entry. Biome themes where it roams: "" means anywhere,
// otherwise it only appears in that terrain (coast/mountain/forest/swamp/plains).
type monster struct {
	Name   string
	MinLvl int64 // first level at which it can appear
	AC     int64 // armor class (target number to hit it)
	Atk    int64 // its attack bonus
	DmgDie int64 // its damage die (dN)
	HP     int64
	Gold   int64  // reward on a kill
	Boss   bool   // a named, high-stakes foe with outsized rewards
	Biome  string // terrain it haunts ("" = anywhere)
}

// bestiary: the common foes (Biome "") roam everywhere; the themed ones below
// only turn up in their terrain, so where you wander shapes what you fight.
var bestiary = []monster{
	{"a giant rat", 0, 10, 0, 4, 4, 1, false, ""},
	{"a goblin", 1, 12, 2, 6, 7, 3, false, ""},
	{"a kobold warren-scout", 2, 12, 3, 4, 6, 4, false, ""},
	{"an orc", 4, 13, 4, 8, 16, 8, false, ""},
	{"a gnoll pack-hunter", 6, 14, 4, 8, 24, 12, false, ""},
	{"an ogre", 9, 11, 5, 10, 38, 22, false, ""},
	{"a wyvern", 13, 15, 6, 8, 55, 45, false, ""},
	{"a young dragon", 18, 17, 7, 12, 85, 110, false, ""},
	// coast
	{"a giant crab", 2, 14, 2, 6, 10, 5, false, "coast"},
	{"a sahuagin raider", 5, 13, 4, 6, 18, 11, false, "coast"},
	// mountain
	{"a griffon", 8, 14, 5, 8, 30, 18, false, "mountain"},
	{"a stone giant", 12, 12, 6, 12, 50, 30, false, "mountain"},
	// forest
	{"a dire wolf", 3, 13, 3, 8, 14, 6, false, "forest"},
	{"a green hag", 10, 15, 5, 8, 36, 24, false, "forest"},
	// swamp
	{"a bog zombie", 4, 9, 3, 6, 20, 7, false, "swamp"},
	{"a will-o'-wisp", 7, 16, 4, 6, 22, 16, false, "swamp"},
	// plains
	{"a bandit raider", 2, 13, 3, 6, 11, 6, false, "plains"},
	{"a manticore", 11, 14, 5, 8, 44, 26, false, "plains"},
	// more common foes, filling the mid-to-high range
	{"a skeleton warrior", 3, 13, 3, 6, 12, 5, false, ""},
	{"a harpy", 7, 14, 4, 6, 26, 14, false, ""},
	{"a basilisk", 10, 15, 5, 8, 40, 28, false, ""},
	{"a chimera", 15, 16, 6, 10, 64, 60, false, ""},
	{"an elder treant", 12, 16, 5, 12, 58, 34, false, "forest"},
	{"a frost giant", 14, 15, 6, 12, 70, 52, false, "mountain"},
	{"a drowned revenant", 9, 12, 4, 8, 34, 20, false, "coast"},
	{"a hydra", 16, 16, 6, 10, 80, 75, false, "swamp"},
	{"a centaur marauder", 8, 14, 4, 8, 30, 18, false, "plains"},
}

// bosses are rare, named legends — far above a normal foe in AC, HP, and damage,
// but they pay out a fortune, several kills, and guaranteed top-tier loot. Each
// gates on a minimum level so low-level idlers aren't fed to a god, and some haunt
// a particular terrain (the Kraken at the coast, Skarnveth in the peaks).
var bosses = []monster{
	{"the Unmoved Mountain", 12, 18, 8, 12, 160, 200, true, ""},
	{"the Kraken of the Sunless Deep", 16, 18, 9, 12, 210, 280, true, "coast"},
	{"Old Vathrek, the Grave Regent", 20, 19, 9, 10, 240, 360, true, "swamp"},
	{"Skarnveth, Mother of Wyrms", 25, 20, 10, 12, 300, 480, true, "mountain"},
	{"Malgrath, Keeper of the Pit", 30, 20, 11, 12, 360, 640, true, ""},
	{"the Bog-Mother Grymalkin", 18, 19, 9, 12, 230, 320, true, "swamp"},
	{"Ymir the Frost Titan", 22, 19, 10, 12, 280, 420, true, "mountain"},
	{"Leviathan of the Tides", 28, 20, 11, 12, 340, 580, true, "coast"},
}

// streamBossOdds is bossOdds on stream, where every hero rolls for their own
// monsters each tick. It comes to about one boss an hour for each of them.
const streamBossOdds = 70

// pickBoss returns an eligible boss and true, on the bossOdds chance, when the
// player is high enough level — and standing in the right terrain for it.
func (m *Manager) pickBoss(level int64, biome string) (monster, bool) {
	odds := bossOdds
	if m.rules.OwnLuck() {
		odds = streamBossOdds
	}
	if m.roll(odds) != 0 {
		return monster{}, false
	}
	var eligible []monster
	for _, b := range bosses {
		if b.MinLvl <= level && (b.Biome == "" || b.Biome == biome) {
			eligible = append(eligible, b)
		}
	}
	if len(eligible) == 0 {
		return monster{}, false
	}
	return eligible[m.roll(len(eligible))], true
}

// pickMonster chooses a level-appropriate foe for the player's terrain. Common
// foes roam anywhere; themed ones only appear in their biome.
func (m *Manager) pickMonster(level int64, biome string) monster {
	var eligible []monster
	for _, mon := range bestiary {
		if mon.MinLvl <= level && (mon.Biome == "" || mon.Biome == biome) {
			eligible = append(eligible, mon)
		}
	}
	if len(eligible) == 0 {
		return bestiary[0]
	}
	return eligible[m.roll(len(eligible))]
}

// strayOdds is ~1-in-N chance that a foe on stream comes from everything a hero's
// level has unlocked, whatever its size, so the field guide can still be finished.
const strayOdds = 10

// nearFoe is how many levels below a hero a foe can be and still count as near.
const nearFoe = 9

// wildFoe is who a hero runs into out there or down a dungeon. Classic picks from
// everything their level has unlocked. On stream it's mostly foes near their
// level, and those keep growing with them: the bestiary stops at level 18.
func (m *Manager) wildFoe(level int64, biome string) monster {
	if m.rules.Name() != "stream" || m.roll(strayOdds) == 0 {
		return m.pickMonster(level, biome)
	}
	least := min(level, toughest) - nearFoe
	for {
		if mon := m.pickMonster(level, biome); mon.MinLvl >= least {
			return mon.grown(level)
		}
	}
}

// toughest is the level that unlocks the last of the regular foes.
var toughest = slices.MaxFunc(bestiary, func(a, b monster) int { return cmp.Compare(a.MinLvl, b.MinLvl) }).MinLvl

// grown is a foe that has kept up with a hero of this level, once the level is
// past the last of the regular foes. Heroes hit about as hard at 100 as at 40, but
// have far more health and gear that heals them, so it's mostly the damage that
// grows.
func (mon monster) grown(level int64) monster {
	over := max(level-max(mon.MinLvl, toughest), 0)
	mon.AC += over / 4
	mon.Atk += over / 4
	mon.DmgDie += over * 3 / 2
	if mon.Boss {
		mon.HP += over
	} else {
		mon.HP += over / 2
	}
	return mon
}

// maybeMonster occasionally throws monsters at online idlers.
func (m *Manager) maybeMonster(ctx context.Context) {
	odds := monsterOdds
	if m.eventKind() == "bloodmoon" { // a Blood Moon draws the monsters out
		odds = 2
	}
	for _, p := range m.struck(odds) {
		m.fightMonster(ctx, p)
	}
}

// fightMonster picks a scaled foe and resolves an encounter for p.
func (m *Manager) fightMonster(ctx context.Context, p player) {
	sheet, _ := m.store.HGetAll(ctx, sheetKey(p.key))
	class, _ := m.store.GetStr(ctx, classKey(p.key))
	if isDowned(sheet, class) {
		return // already down — can't fight
	}
	if m.rules.Name() == "stream" && sheet["dgn"] > 0 {
		return // underground, they only meet what's in the rooms
	}
	if m.rules.Name() == "stream" && curHP(sheet, class)*2 < maxHP(sheet, class) {
		return // let them mend, or one bad fight leads straight to the next
	}
	biome := biomeOf(sheet["mx"], sheet["my"])
	mon := m.wildFoe(sheet["level"], biome)
	if boss, ok := m.pickBoss(sheet["level"], biome); ok {
		mon = boss
		if m.rules.Name() == "stream" {
			mon = boss.grown(sheet["level"])
		}
		m.drama(p.network, p.channel,
			"🌩️ the sky darkens and the ground splits — %s rises to challenge %s!", mon.Name, p)
	}
	m.resolveFight(ctx, p, sheet, class, mon)
}

// resolveFight runs the round-by-round combat, applies the outcome and returns it:
// FightWon, FightLost or FightFled.
func (m *Manager) resolveFight(ctx context.Context, p player, sheet map[string]int64, class string, mon monster) string {
	startHP := curHP(sheet, class)
	pHP := startHP
	pAC := 10 + abilityMod(sheet["dex"])
	pAtk := 2 + sheet["level"]/4 + classAttackMod(sheet, class)
	switch sheet["law"] { // ethical axis: lawful is disciplined, chaotic is reckless
	case 1:
		pAC++ // lawful: +AC
	case 2:
		pAtk++ // chaotic: +attack
	}
	// the local sky leans on the fight: fog blinds you, a storm steadies your foe.
	switch m.weatherAt(biomeOf(sheet["mx"], sheet["my"])) {
	case "fog":
		pAtk -= fogAtkPenalty
	case "storm":
		mon.Atk += stormAtkBonus
	}
	pDmgBonus := classAttackMod(sheet, class)
	if pDmgBonus < 0 {
		pDmgBonus = 0
	}
	if pet, ok := m.petOf(ctx, p.key); ok { // a companion fights at your side
		pAtk += pet.Atk
		pDmgBonus += pet.Dmg
	}
	if blessed(sheet) { // a temple blessing sharpens your blows
		pAtk += blessAtk
		pDmgBonus += blessDmg
	}
	am := affixesOf(sheet) // magical properties on the equipped gear
	pAtk += am.swift
	pAtk += m.guildMight(p.key) // a guild's "might" perk backs every member
	cm := classCombat(class, sheet)
	usedAbility := false
	monHP := mon.HP
	fight := &Fight{
		Foe: mon.Name, Boss: mon.Boss, Biome: biomeOf(sheet["mx"], sheet["my"]),
		HP: startHP, MaxHP: maxHP(sheet, class), FoeHP: mon.HP, Rounds: []Round{},
	}
	if sheet["dgn"] > 0 {
		fight.Dungeon = m.dungeonOf(ctx, p.key)
		fight.Boss = fight.Boss || sheet["dgn"] == 1 // its lord keeps the last room
	}
	crit := false

	swing := func() bool { // one weapon attack; returns whether it landed
		face := int64(m.roll(20) + 1)
		if face+pAtk < mon.AC {
			return false
		}
		dmg := int64(m.roll(8)+1) + pDmgBonus
		if face >= 20-am.keen { // keen gear widens the critical range
			dmg *= 2
			crit = true
		}
		monHP -= dmg
		if am.lifesteal > 0 && pHP < startHP { // vampiric gear drinks the wound
			if pHP += am.lifesteal; pHP > startHP {
				pHP = startHP
			}
		}
		return true
	}

	for round := 0; round < 30 && pHP > 0 && monHP > 0; round++ {
		before, taken := monHP, int64(0)
		crit = false
		keep := func() {
			fight.Rounds = append(fight.Rounds, Round{
				Dealt: before - monHP, Taken: taken, Crit: crit, HP: max(pHP, 0), FoeHP: max(monHP, 0),
			})
		}
		hit := swing()
		for k := 0; k < cm.extraAttacks; k++ { // fighter: Extra Attack
			if swing() {
				hit, usedAbility = true, true
			}
		}
		if hit && cm.bonusOnHit > 0 { // rogue/ranger: Sneak Attack / Hunter's Mark
			monHP -= cm.bonusOnHit
			usedAbility = true
		}
		if cm.autoDmg > 0 { // wizard: Arcane Bolt
			monHP -= cm.autoDmg
			usedAbility = true
		}
		if monHP <= 0 {
			keep()
			break
		}
		// bard: Cutting Words may spoil the monster's swing.
		if cm.negateChance > 0 && m.roll(cm.negateChance) == 0 {
			usedAbility = true
		} else if int64(m.roll(20)+1)+mon.Atk >= pAC {
			hurt := int64(m.roll(int(mon.DmgDie))+1) - am.warded // warded gear blunts it
			if hurt < 1 {
				hurt = 1 // even the best armor lets something through
			}
			pHP -= hurt
			taken = hurt
			monHP -= am.thorns // thorned gear bites back
		}
		if cm.selfHeal > 0 && pHP < startHP { // cleric: Healing Word
			pHP += cm.selfHeal
			if pHP > startHP {
				pHP = startHP
			}
			usedAbility = true
		}
		keep()
	}

	switch {
	case monHP <= 0:
		fight.Result = FightWon
	case pHP <= 0:
		fight.Result = FightLost
	default:
		fight.Result = FightFled
	}

	taken := startHP - pHP
	if taken > 0 {
		m.damage(ctx, p.key, taken)
	}
	var gold, reward int64
	if monHP <= 0 {
		lo, hi := 8, 14
		if mon.Boss {
			lo, hi = 22, 35
		}
		gold = m.guildFortune(p.key, m.harvestGold(mon.Gold)) // festival + guild fortune
		reward = m.pctOfTTL(ctx, p.key, lo, hi)
		fight.Gold, fight.Closer = gold, reward
	}
	// Before any line that gives it away: a page acts the fight out first.
	m.publish(Event{Kind: EventFight, Hero: p.key, Fight: fight})
	if taken > 0 && venomous[mon.Name] { // a venom-bearer that drew blood leaves you poisoned
		m.applyPoison(ctx, p, poisonTicks)
	}

	if monHP <= 0 {
		flourish := ""
		if usedAbility && cm.ability != "" {
			flourish = " with " + cm.ability
		}
		if mon.Boss {
			_, _ = m.store.HIncr(ctx, sheetKey(p.key), "ttl", -reward)
			_, _ = m.store.HIncr(ctx, sheetKey(p.key), "gold", gold)
			_, _ = m.store.HIncr(ctx, sheetKey(p.key), "kills", bossKills)
			m.drama(p.network, p.channel,
				"🏆 %s has slain %s%s! a legend is born — +%dg, %d kills, and %s toward glory.",
				p, mon.Name, flourish, gold, bossKills, dur(reward))
			// guaranteed top-tier spoils: two drops rolled as if far higher level.
			m.findItem(ctx, p, sheet["level"]+30)
			m.findItem(ctx, p, sheet["level"]+30)
			if pet := m.maybeTamePet(ctx, p.key); pet != "" {
				m.drama(p.network, p.channel,
					"🐾 from the carnage a %s emerges and takes to %s — a new companion joins the hunt!", pet, p)
			}
			m.recordKill(ctx, p.key, mon.Name)
			m.checkCombatFeats(ctx, p, true)
			m.questKillCredit(ctx, p.key)
			m.bumpStat("kills", 1)
			m.bumpStat("bosses", 1)
			m.bumpStat("gold", gold)
			return fight.Result
		}
		_, _ = m.store.HIncr(ctx, sheetKey(p.key), "ttl", -reward)
		_, _ = m.store.HIncr(ctx, sheetKey(p.key), "gold", gold)
		_, _ = m.store.HIncr(ctx, sheetKey(p.key), "kills", 1)
		m.drama(p.network, p.channel,
			"⚔️ %s slew %s%s — +%dg, %s closer to the next level.", p, mon.Name, flourish, gold, dur(reward))
		if m.roll(3) == 0 {
			m.findItem(ctx, p, sheet["level"])
		}
		m.recordKill(ctx, p.key, mon.Name)
		m.checkCombatFeats(ctx, p, false)
		m.questKillCredit(ctx, p.key)
		m.bumpStat("kills", 1)
		m.bumpStat("gold", gold)
		return fight.Result
	}

	if pHP <= 0 {
		m.drama(p.network, p.channel,
			"💀 %s was felled by %s and left for dead — they must recover before pressing on.", p, mon.Name)
		return fight.Result
	}
	m.aside(p.network, p.channel, "🩸 %s fled %s, bloodied but alive.", p, mon.Name)
	return fight.Result
}
