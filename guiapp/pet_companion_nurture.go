package guiapp

import (
	"database/sql"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/guiapp/petpack"
)

// PetCareAction enumerates the supported nurturing interactions with the
// desktop companion. All persistence uses normalized SQLite tables in
// pet-rearing.db (no JSON files or JSON blobs).
const (
	PetCareActionPet  = "pet"
	PetCareActionFeed = "feed"
	PetCareActionPlay = "play"
	PetCareActionNap  = "nap"
)

// PetCompanionMilestone represents one unlocked companionship milestone row.
type PetCompanionMilestone struct {
	Key          string `json:"key"`
	AchievedUnix int64  `json:"achieved_unix"`
	ProgressVal  int64  `json:"progress_val"`
}

// PetCompanionActionState describes one care button's cooldown & availability.
type PetCompanionActionState struct {
	Action            string `json:"action"`
	Available         bool   `json:"available"`
	CooldownRemainSec int    `json:"cooldown_remain_sec"`
	Reason            string `json:"reason,omitempty"`
}

// PetAnimationPerfSummary exposes lightweight render-engine telemetry to the UI.
type PetAnimationPerfSummary struct {
	Mode              string  `json:"mode"`
	FrameCount        uint64  `json:"frame_count"`
	AvgRenderMS       float64 `json:"avg_render_ms"`
	MaxRenderMS       float64 `json:"max_render_ms"`
	PoseBlends        uint64  `json:"pose_blends"`
	SpringActiveBones int     `json:"spring_active_bones"`
	TargetFPS         int     `json:"target_fps"`
}

// PetCompanionStatus is the full companionship & nurturing snapshot returned to
// the frontend settings UI and right-click companion menus.
type PetCompanionStatus struct {
	PackID            string                    `json:"pack_id"`
	BondLevel         int                       `json:"bond_level"`
	BondKey           string                    `json:"bond_key"`
	AffectionXP       int64                     `json:"affection_xp"`
	NextLevelXP       int64                     `json:"next_level_xp"`
	LevelFloorXP      int64                     `json:"level_floor_xp"`
	MoodScore         int                       `json:"mood_score"`
	MoodTag           string                    `json:"mood_tag"`
	EnergyScore       int                       `json:"energy_score"`
	StreakDays        int                       `json:"streak_days"`
	LastActiveDay     string                    `json:"last_active_day"`
	PetCount          int64                     `json:"pet_count"`
	FeedCount         int64                     `json:"feed_count"`
	PlayCount         int64                     `json:"play_count"`
	NapCount          int64                     `json:"nap_count"`
	TaskAssistCount   int64                     `json:"task_assist_count"`
	RearingLoadedMS   int64                     `json:"rearing_loaded_ms"`
	RearingStageID    string                    `json:"rearing_stage_id"`
	RearingNextStage  string                    `json:"rearing_next_stage"`
	RearingNextNeedMS int64                     `json:"rearing_next_need_ms"`
	ActiveAdornments  []string                  `json:"active_adornments"`
	Milestones        []PetCompanionMilestone   `json:"milestones"`
	Actions           []PetCompanionActionState `json:"actions"`
	Greeting          string                    `json:"greeting"`
	Perf              PetAnimationPerfSummary   `json:"perf"`
}

// PetCareActionResult is returned after invoking a care action (`pet`, `feed`,
// `play`, `nap`).
type PetCareActionResult struct {
	OK                bool               `json:"ok"`
	Action            string             `json:"action"`
	PackID            string             `json:"pack_id"`
	DeltaXP           int64              `json:"delta_xp"`
	DeltaMood         int                `json:"delta_mood"`
	DeltaEnergy       int                `json:"delta_energy"`
	CreditMS          int64              `json:"credit_ms"`
	LeveledUp         bool               `json:"leveled_up"`
	NewBondLevel      int                `json:"new_bond_level"`
	UnlockedMilestone string             `json:"unlocked_milestone,omitempty"`
	CooldownRemainSec int                `json:"cooldown_remain_sec,omitempty"`
	Message           string             `json:"message"`
	Status            PetCompanionStatus `json:"status"`
}

type petNurtureProfile struct {
	packID          string
	affectionXP     int64
	moodScore       int
	energyScore     int
	streakDays      int
	lastActiveDay   string
	petCount        int64
	feedCount       int64
	playCount       int64
	napCount        int64
	taskAssistCount int64
	lastPetUnix     int64
	lastFeedUnix    int64
	lastPlayUnix    int64
	lastNapUnix     int64
	updatedUnix     int64
}

type petBondTier struct {
	level   int
	key     string
	floorXP int64
	nextXP  int64
}

var petBondTiers = []petBondTier{
	{level: 1, key: "lv1_meet", floorXP: 0, nextXP: 100},
	{level: 2, key: "lv2_sync", floorXP: 100, nextXP: 300},
	{level: 3, key: "lv3_pal", floorXP: 300, nextXP: 700},
	{level: 4, key: "lv4_close", floorXP: 700, nextXP: 1500},
	{level: 5, key: "lv5_soul", floorXP: 1500, nextXP: 1500},
}

func petBondTierForXP(xp int64) petBondTier {
	if xp < 0 {
		xp = 0
	}
	chosen := petBondTiers[0]
	for _, tier := range petBondTiers {
		if xp >= tier.floorXP {
			chosen = tier
		}
	}
	return chosen
}

type petCareSpec struct {
	action         string
	cooldownSec    int64
	deltaXP        int64
	deltaMood      int
	deltaEnergy    int
	minEnergy      int
	creditMS       int64
	clip           string
	expression     string
	gaze           string
	cue            string
	emotionHoldMS  int64
	defaultMessage string
}

var petCareSpecs = map[string]petCareSpec{
	PetCareActionPet: {
		action:         PetCareActionPet,
		cooldownSec:    30,
		deltaXP:        12,
		deltaMood:      14,
		deltaEnergy:    2,
		minEnergy:      0,
		creditMS:       10_000,
		clip:           "react_care_pet",
		expression:     "expr_affectionate",
		gaze:           "gaze_center",
		cue:            "purr",
		emotionHoldMS:  4200,
		defaultMessage: "petted",
	},
	PetCareActionFeed: {
		action:         PetCareActionFeed,
		cooldownSec:    120,
		deltaXP:        18,
		deltaMood:      12,
		deltaEnergy:    24,
		minEnergy:      0,
		creditMS:       15_000,
		clip:           "react_care_feed",
		expression:     "expr_excited",
		gaze:           "gaze_center",
		cue:            "eat",
		emotionHoldMS:  4200,
		defaultMessage: "fed",
	},
	PetCareActionPlay: {
		action:         PetCareActionPlay,
		cooldownSec:    60,
		deltaXP:        22,
		deltaMood:      20,
		deltaEnergy:    -10,
		minEnergy:      15,
		creditMS:       18_000,
		clip:           "react_care_play",
		expression:     "expr_playful",
		gaze:           "gaze_wander",
		cue:            "play",
		emotionHoldMS:  4500,
		defaultMessage: "played",
	},
	PetCareActionNap: {
		action:         PetCareActionNap,
		cooldownSec:    180,
		deltaXP:        10,
		deltaMood:      8,
		deltaEnergy:    35,
		minEnergy:      0,
		creditMS:       12_000,
		clip:           "react_care_nap",
		expression:     "expr_sleepy",
		gaze:           "gaze_center",
		cue:            "yawn",
		emotionHoldMS:  4800,
		defaultMessage: "napped",
	},
}

func ensurePetNurtureSchema(db *sql.DB) error {
	if db == nil {
		return nil
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS pet_nurture_profile (
		pack_id TEXT PRIMARY KEY,
		affection_xp INTEGER NOT NULL DEFAULT 0,
		mood_score INTEGER NOT NULL DEFAULT 75,
		energy_score INTEGER NOT NULL DEFAULT 85,
		streak_days INTEGER NOT NULL DEFAULT 0,
		last_active_day TEXT NOT NULL DEFAULT '',
		pet_count INTEGER NOT NULL DEFAULT 0,
		feed_count INTEGER NOT NULL DEFAULT 0,
		play_count INTEGER NOT NULL DEFAULT 0,
		nap_count INTEGER NOT NULL DEFAULT 0,
		task_assist_count INTEGER NOT NULL DEFAULT 0,
		last_pet_unix INTEGER NOT NULL DEFAULT 0,
		last_feed_unix INTEGER NOT NULL DEFAULT 0,
		last_play_unix INTEGER NOT NULL DEFAULT 0,
		last_nap_unix INTEGER NOT NULL DEFAULT 0,
		updated_unix INTEGER NOT NULL DEFAULT 0
	)`); err != nil {
		return err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS pet_nurture_milestones (
		pack_id TEXT NOT NULL,
		milestone_key TEXT NOT NULL,
		achieved_unix INTEGER NOT NULL,
		progress_val INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (pack_id, milestone_key)
	)`); err != nil {
		return err
	}
	return nil
}

func defaultPetNurtureProfile(packID string, now time.Time) petNurtureProfile {
	return petNurtureProfile{
		packID:      packID,
		moodScore:   76,
		energyScore: 86,
		updatedUnix: now.Unix(),
	}
}

func clampPetScore(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// applyPetNurtureDrift models gentle, non-punitive mood and energy drift
// between interactions so the pet feels alive across a full workday.
func applyPetNurtureDrift(p petNurtureProfile, now time.Time) petNurtureProfile {
	if p.updatedUnix <= 0 {
		p.moodScore = clampPetScore(p.moodScore, 0, 100)
		p.energyScore = clampPetScore(p.energyScore, 0, 100)
		return p
	}
	elapsed := now.Unix() - p.updatedUnix
	if elapsed <= 0 {
		p.moodScore = clampPetScore(p.moodScore, 0, 100)
		p.energyScore = clampPetScore(p.energyScore, 0, 100)
		return p
	}
	// Overnight / long break (>6h) lets the pet rest back toward 88 energy.
	if elapsed >= 6*3600 {
		if p.energyScore < 88 {
			restGain := int((elapsed - 4*3600) / 1800)
			p.energyScore = clampPetScore(p.energyScore+restGain, p.energyScore, 88)
		}
	} else {
		// Gentle awake energy spend: -1 per 30 minutes, floored at 30.
		drain := int(elapsed / 1800)
		if drain > 0 && p.energyScore > 30 {
			p.energyScore -= drain
			if p.energyScore < 30 {
				p.energyScore = 30
			}
		}
	}
	// Mood drifts gently toward calm baseline (70), never dropping below 48 on its own.
	moodSteps := int(elapsed / 2700) // every 45 min
	if moodSteps > 0 {
		if p.moodScore > 70 {
			p.moodScore -= moodSteps
			if p.moodScore < 70 {
				p.moodScore = 70
			}
		} else if p.moodScore < 64 {
			p.moodScore += moodSteps / 2
			if p.moodScore > 64 {
				p.moodScore = 64
			}
		}
	}
	p.moodScore = clampPetScore(p.moodScore, 0, 100)
	p.energyScore = clampPetScore(p.energyScore, 0, 100)
	return p
}

func advancePetStreak(p *petNurtureProfile, now time.Time) {
	if p == nil {
		return
	}
	today := now.Format("2006-01-02")
	if p.lastActiveDay == today {
		if p.streakDays < 1 {
			p.streakDays = 1
		}
		return
	}
	yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")
	if p.lastActiveDay == yesterday && p.streakDays > 0 {
		p.streakDays++
	} else {
		p.streakDays = 1
	}
	p.lastActiveDay = today
}

func petMoodTag(mood, energy int) string {
	switch {
	case energy <= 25:
		return "sleepy"
	case mood >= 90:
		return "excited"
	case mood >= 80:
		return "affectionate"
	case mood >= 68:
		return "pleased"
	case mood >= 52:
		return "calm"
	default:
		return "shy"
	}
}

func petContextualGreeting(now time.Time, mood, energy, bondLevel int) string {
	if energy <= 25 {
		return "sleepy"
	}
	if mood >= 90 {
		return "ecstatic"
	}
	hour := now.Hour()
	switch {
	case hour >= 5 && hour < 11:
		return "morning"
	case hour >= 11 && hour < 14:
		return "noon"
	case hour >= 14 && hour < 18:
		return "afternoon"
	case hour >= 18 && hour < 23:
		return "evening"
	default:
		if bondLevel >= 3 {
			return "late_night_close"
		}
		return "late_night"
	}
}

func (a *App) loadPetNurtureProfileLocked(packID string, now time.Time) petNurtureProfile {
	p := defaultPetNurtureProfile(packID, now)
	a.openPetRearingDBLocked()
	if a.petRearing.db == nil {
		return p
	}
	err := a.petRearing.db.QueryRow(`SELECT
		affection_xp, mood_score, energy_score, streak_days, last_active_day,
		pet_count, feed_count, play_count, nap_count, task_assist_count,
		last_pet_unix, last_feed_unix, last_play_unix, last_nap_unix, updated_unix
		FROM pet_nurture_profile WHERE pack_id = ?`, packID).Scan(
		&p.affectionXP, &p.moodScore, &p.energyScore, &p.streakDays, &p.lastActiveDay,
		&p.petCount, &p.feedCount, &p.playCount, &p.napCount, &p.taskAssistCount,
		&p.lastPetUnix, &p.lastFeedUnix, &p.lastPlayUnix, &p.lastNapUnix, &p.updatedUnix,
	)
	if err != nil {
		return defaultPetNurtureProfile(packID, now)
	}
	return applyPetNurtureDrift(p, now)
}

func (a *App) savePetNurtureProfileLocked(p petNurtureProfile, now time.Time) {
	if strings.TrimSpace(p.packID) == "" {
		return
	}
	a.openPetRearingDBLocked()
	if a.petRearing.db == nil {
		return
	}
	p.updatedUnix = now.Unix()
	p.moodScore = clampPetScore(p.moodScore, 0, 100)
	p.energyScore = clampPetScore(p.energyScore, 0, 100)
	_, err := a.petRearing.db.Exec(`INSERT INTO pet_nurture_profile (
		pack_id, affection_xp, mood_score, energy_score, streak_days, last_active_day,
		pet_count, feed_count, play_count, nap_count, task_assist_count,
		last_pet_unix, last_feed_unix, last_play_unix, last_nap_unix, updated_unix
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(pack_id) DO UPDATE SET
		affection_xp = excluded.affection_xp,
		mood_score = excluded.mood_score,
		energy_score = excluded.energy_score,
		streak_days = excluded.streak_days,
		last_active_day = excluded.last_active_day,
		pet_count = excluded.pet_count,
		feed_count = excluded.feed_count,
		play_count = excluded.play_count,
		nap_count = excluded.nap_count,
		task_assist_count = excluded.task_assist_count,
		last_pet_unix = excluded.last_pet_unix,
		last_feed_unix = excluded.last_feed_unix,
		last_play_unix = excluded.last_play_unix,
		last_nap_unix = excluded.last_nap_unix,
		updated_unix = excluded.updated_unix`,
		p.packID, p.affectionXP, p.moodScore, p.energyScore, p.streakDays, p.lastActiveDay,
		p.petCount, p.feedCount, p.playCount, p.napCount, p.taskAssistCount,
		p.lastPetUnix, p.lastFeedUnix, p.lastPlayUnix, p.lastNapUnix, p.updatedUnix,
	)
	if err != nil {
		log.Printf("[pet-nurture] save profile: %v", err)
	}
}

func (a *App) loadPetMilestonesLocked(packID string) []PetCompanionMilestone {
	a.openPetRearingDBLocked()
	if a.petRearing.db == nil {
		return nil
	}
	rows, err := a.petRearing.db.Query(
		`SELECT milestone_key, achieved_unix, progress_val FROM pet_nurture_milestones WHERE pack_id = ? ORDER BY achieved_unix ASC, milestone_key ASC`,
		packID,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []PetCompanionMilestone
	for rows.Next() {
		var m PetCompanionMilestone
		if err := rows.Scan(&m.Key, &m.AchievedUnix, &m.ProgressVal); err == nil {
			out = append(out, m)
		}
	}
	return out
}

func (a *App) unlockPetMilestoneLocked(packID, key string, progressVal int64, now time.Time) bool {
	if strings.TrimSpace(packID) == "" || strings.TrimSpace(key) == "" {
		return false
	}
	a.openPetRearingDBLocked()
	if a.petRearing.db == nil {
		return false
	}
	res, err := a.petRearing.db.Exec(
		`INSERT OR IGNORE INTO pet_nurture_milestones (pack_id, milestone_key, achieved_unix, progress_val) VALUES (?, ?, ?, ?)`,
		packID, key, now.Unix(), progressVal,
	)
	if err != nil {
		return false
	}
	affected, err := res.RowsAffected()
	return err == nil && affected > 0
}

func (a *App) evaluatePetMilestonesLocked(p petNurtureProfile, stageID string, now time.Time) string {
	var firstNew string
	unlock := func(key string, val int64) {
		if a.unlockPetMilestoneLocked(p.packID, key, val, now) && firstNew == "" {
			firstNew = key
		}
	}
	totalCare := p.petCount + p.feedCount + p.playCount + p.napCount
	if totalCare >= 1 {
		unlock("first_care", totalCare)
	}
	if totalCare >= 25 {
		unlock("care_master_25", totalCare)
	}
	if p.affectionXP >= 100 {
		unlock("affection_100", p.affectionXP)
	}
	if p.affectionXP >= 300 {
		unlock("affection_300", p.affectionXP)
	}
	if p.affectionXP >= 700 {
		unlock("affection_700", p.affectionXP)
	}
	if p.affectionXP >= 1500 {
		unlock("affection_1500", p.affectionXP)
	}
	if p.streakDays >= 3 {
		unlock("streak_3", int64(p.streakDays))
	}
	if p.streakDays >= 7 {
		unlock("streak_7", int64(p.streakDays))
	}
	if p.taskAssistCount >= 10 {
		unlock("task_helper_10", p.taskAssistCount)
	}
	if stageID != "" {
		unlock("rearing_"+stageID, 1)
	}
	return firstNew
}

func isSafeCompanionPackID(id string) bool {
	if id == "" || len(id) > 128 || id == "." || id == ".." {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c < 0x20 || c == '/' || c == '\\' || c == 0x7f {
			return false
		}
	}
	return true
}

func (a *App) resolveCompanionPackID(packID string) string {
	packID = strings.TrimSpace(packID)
	if isSafeCompanionPackID(packID) {
		return packID
	}
	a.petRearing.mu.Lock()
	live := ""
	if a.petRearing.running {
		live = strings.TrimSpace(a.petRearing.pack)
	}
	a.petRearing.mu.Unlock()
	if isSafeCompanionPackID(live) {
		return live
	}
	if cfg, err := a.LoadConfig(); err == nil {
		if skin := strings.TrimSpace(cfg.PetSkin); isSafeCompanionPackID(skin) {
			return skin
		}
	}
	return petpack.DefaultPackID
}

func petCareCooldownRemain(lastUnix, cooldownSec int64, now time.Time) int {
	if lastUnix <= 0 || cooldownSec <= 0 {
		return 0
	}
	rem := (lastUnix + cooldownSec) - now.Unix()
	if rem <= 0 {
		return 0
	}
	return int(rem)
}

func effectivePetStreakDays(p petNurtureProfile, now time.Time) int {
	if p.streakDays <= 0 || p.lastActiveDay == "" {
		return 0
	}
	today := now.Format("2006-01-02")
	yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")
	if p.lastActiveDay == today || p.lastActiveDay == yesterday {
		return p.streakDays
	}
	return 0
}

// queryPetRearingLoadedMSLocked reads loaded_ms for packID without touching
// the live running pet's savedValid/savedPack/lastSavedAt write-coalescing state.
func (a *App) queryPetRearingLoadedMSLocked(packID string) int64 {
	a.openPetRearingDBLocked()
	if a.petRearing.db == nil {
		return 0
	}
	var loaded int64
	if err := a.petRearing.db.QueryRow(`SELECT loaded_ms FROM pet_rearing WHERE pack_id = ?`, packID).Scan(&loaded); err != nil {
		return 0
	}
	if loaded < 0 {
		return 0
	}
	return loaded
}

func (a *App) buildPetCompanionStatusLocked(packID string, p petNurtureProfile, loadedMS int64, now time.Time) PetCompanionStatus {
	tier := petBondTierForXP(p.affectionXP)
	stageID := ""
	nextStage := ""
	var nextNeedMS int64
	var adornments []string
	if reg := petpack.EnsureGlobal(); reg != nil {
		if manifest, ok := reg.Get(packID); ok && manifest != nil {
			adornments = petpack.ActiveAdornmentSlots(manifest, loadedMS)
			if stage, found := petpack.ActiveRearingStage(manifest.Rearing.Stages, loadedMS); found {
				stageID = stage.ID
			}
			for _, st := range manifest.Rearing.Stages {
				if st.AfterMS > loadedMS {
					if nextStage == "" || st.AfterMS-loadedMS < nextNeedMS {
						nextStage = st.ID
						nextNeedMS = st.AfterMS - loadedMS
					}
				}
			}
		}
	}
	if adornments == nil {
		adornments = []string{}
	}
	milestones := a.loadPetMilestonesLocked(packID)
	if milestones == nil {
		milestones = []PetCompanionMilestone{}
	}
	actionOrder := []string{PetCareActionPet, PetCareActionFeed, PetCareActionPlay, PetCareActionNap}
	actions := make([]PetCompanionActionState, 0, len(actionOrder))
	for _, act := range actionOrder {
		spec := petCareSpecs[act]
		var lastUnix int64
		switch act {
		case PetCareActionPet:
			lastUnix = p.lastPetUnix
		case PetCareActionFeed:
			lastUnix = p.lastFeedUnix
		case PetCareActionPlay:
			lastUnix = p.lastPlayUnix
		case PetCareActionNap:
			lastUnix = p.lastNapUnix
		}
		rem := petCareCooldownRemain(lastUnix, spec.cooldownSec, now)
		st := PetCompanionActionState{
			Action:            act,
			Available:         rem == 0,
			CooldownRemainSec: rem,
		}
		if rem > 0 {
			st.Reason = "cooldown"
		} else if spec.minEnergy > 0 && p.energyScore < spec.minEnergy {
			st.Available = false
			st.Reason = "low_energy"
		}
		actions = append(actions, st)
	}
	return PetCompanionStatus{
		PackID:            packID,
		BondLevel:         tier.level,
		BondKey:           tier.key,
		AffectionXP:       p.affectionXP,
		NextLevelXP:       tier.nextXP,
		LevelFloorXP:      tier.floorXP,
		MoodScore:         p.moodScore,
		MoodTag:           petMoodTag(p.moodScore, p.energyScore),
		EnergyScore:       p.energyScore,
		StreakDays:        effectivePetStreakDays(p, now),
		LastActiveDay:     p.lastActiveDay,
		PetCount:          p.petCount,
		FeedCount:         p.feedCount,
		PlayCount:         p.playCount,
		NapCount:          p.napCount,
		TaskAssistCount:   p.taskAssistCount,
		RearingLoadedMS:   loadedMS,
		RearingStageID:    stageID,
		RearingNextStage:  nextStage,
		RearingNextNeedMS: nextNeedMS,
		ActiveAdornments:  adornments,
		Milestones:        milestones,
		Actions:           actions,
		Greeting:          petContextualGreeting(now, p.moodScore, p.energyScore, tier.level),
	}
}

func (a *App) getPetCompanionStatusAt(packID string, now time.Time) PetCompanionStatus {
	if a == nil {
		return PetCompanionStatus{}
	}
	packID = a.resolveCompanionPackID(packID)
	a.petRearing.mu.Lock()
	opened := a.petRearing.db == nil
	var loadedMS int64
	if a.petRearing.running && a.petRearing.pack == packID {
		loadedMS = a.petRearing.loaded
	} else {
		loadedMS = a.queryPetRearingLoadedMSLocked(packID)
	}
	profile := a.loadPetNurtureProfileLocked(packID, now)
	status := a.buildPetCompanionStatusLocked(packID, profile, loadedMS, now)
	if opened && !a.petRearing.running {
		a.closePetRearingDBLocked()
	}
	a.petRearing.mu.Unlock()
	status.Perf = a.queryPetAnimationPerfSummary()
	return status
}

func (a *App) performPetCareActionAt(packID, action string, now time.Time) PetCareActionResult {
	if a == nil {
		return PetCareActionResult{OK: false, Action: action, Message: "unavailable"}
	}
	action = strings.ToLower(strings.TrimSpace(action))
	spec, ok := petCareSpecs[action]
	if !ok {
		return PetCareActionResult{OK: false, Action: action, Message: fmt.Sprintf("unknown care action %q", action)}
	}
	packID = a.resolveCompanionPackID(packID)

	a.petRearing.mu.Lock()
	opened := a.petRearing.db == nil
	wasRunningPack := a.petRearing.running && a.petRearing.pack == packID
	var loadedMS int64
	if wasRunningPack {
		loadedMS = a.petRearing.loaded
	} else {
		loadedMS = a.queryPetRearingLoadedMSLocked(packID)
	}
	p := a.loadPetNurtureProfileLocked(packID, now)
	var lastUnix int64
	switch action {
	case PetCareActionPet:
		lastUnix = p.lastPetUnix
	case PetCareActionFeed:
		lastUnix = p.lastFeedUnix
	case PetCareActionPlay:
		lastUnix = p.lastPlayUnix
	case PetCareActionNap:
		lastUnix = p.lastNapUnix
	}
	if rem := petCareCooldownRemain(lastUnix, spec.cooldownSec, now); rem > 0 {
		status := a.buildPetCompanionStatusLocked(packID, p, loadedMS, now)
		if opened && !a.petRearing.running {
			a.closePetRearingDBLocked()
		}
		a.petRearing.mu.Unlock()
		status.Perf = a.queryPetAnimationPerfSummary()
		return PetCareActionResult{
			OK:                false,
			Action:            action,
			PackID:            packID,
			CooldownRemainSec: rem,
			Message:           "cooldown",
			Status:            status,
		}
	}
	if spec.minEnergy > 0 && p.energyScore < spec.minEnergy {
		status := a.buildPetCompanionStatusLocked(packID, p, loadedMS, now)
		if opened && !a.petRearing.running {
			a.closePetRearingDBLocked()
		}
		a.petRearing.mu.Unlock()
		status.Perf = a.queryPetAnimationPerfSummary()
		return PetCareActionResult{
			OK:      false,
			Action:  action,
			PackID:  packID,
			Message: "low_energy",
			Status:  status,
		}
	}

	oldTier := petBondTierForXP(p.affectionXP)
	oldMood := p.moodScore
	oldEnergy := p.energyScore

	p.affectionXP += spec.deltaXP
	p.moodScore = clampPetScore(p.moodScore+spec.deltaMood, 0, 100)
	p.energyScore = clampPetScore(p.energyScore+spec.deltaEnergy, 0, 100)
	advancePetStreak(&p, now)
	switch action {
	case PetCareActionPet:
		p.petCount++
		p.lastPetUnix = now.Unix()
	case PetCareActionFeed:
		p.feedCount++
		p.lastFeedUnix = now.Unix()
	case PetCareActionPlay:
		p.playCount++
		p.lastPlayUnix = now.Unix()
	case PetCareActionNap:
		p.napCount++
		p.lastNapUnix = now.Unix()
	}

	newTier := petBondTierForXP(p.affectionXP)
	leveledUp := newTier.level > oldTier.level

	var stageCmd rearingWindow
	var deliverStage bool
	stageID := ""
	if wasRunningPack {
		a.petRearing.loaded += spec.creditMS
		loadedMS = a.petRearing.loaded
		stageCmd = a.planPetRearingLocked()
		stageID = stageCmd.stageID
		a.savePetRearingLocked()
		deliverStage = true
	} else {
		loadedMS += spec.creditMS
		if a.petRearing.pack == packID {
			a.petRearing.loaded = loadedMS
		}
		// Persist rearing progress even if the floating window is currently hidden.
		if a.petRearing.db != nil {
			_, _ = a.petRearing.db.Exec(`INSERT INTO pet_rearing(pack_id, loaded_ms, announced, updated_unix)
				VALUES(?, ?, '', ?)
				ON CONFLICT(pack_id) DO UPDATE SET
					loaded_ms = excluded.loaded_ms,
					updated_unix = excluded.updated_unix`,
				packID, loadedMS, now.Unix())
			if a.petRearing.pack == packID {
				a.petRearing.savedValid = true
				a.petRearing.savedPack = packID
				a.petRearing.savedLoaded = loadedMS
			}
		}
		if reg := petpack.EnsureGlobal(); reg != nil {
			if manifest, ok := reg.Get(packID); ok && manifest != nil {
				if st, found := petpack.ActiveRearingStage(manifest.Rearing.Stages, loadedMS); found {
					stageID = st.ID
				}
			}
		}
	}

	a.savePetNurtureProfileLocked(p, now)
	unlocked := a.evaluatePetMilestonesLocked(p, stageID, now)
	if unlocked == "" && deliverStage && stageCmd.refreshBuddy && stageID != "" {
		unlocked = "rearing_" + stageID
	}
	status := a.buildPetCompanionStatusLocked(packID, p, loadedMS, now)
	if opened && !a.petRearing.running {
		a.closePetRearingDBLocked()
	}
	a.petRearing.mu.Unlock()

	if deliverStage {
		a.deliverPetRearing(stageCmd)
	}

	clip := spec.clip
	expr := spec.expression
	gaze := spec.gaze
	cue := spec.cue
	holdMS := spec.emotionHoldMS
	if leveledUp {
		clip = "react_stage_levelup"
		expr = "expr_excited"
		cue = "level_up"
		holdMS = 5200
	}
	a.dispatchPetCareReaction(packID, clip, expr, gaze, cue, holdMS)

	status.Perf = a.queryPetAnimationPerfSummary()
	return PetCareActionResult{
		OK:                true,
		Action:            action,
		PackID:            packID,
		DeltaXP:           spec.deltaXP,
		DeltaMood:         p.moodScore - oldMood,
		DeltaEnergy:       p.energyScore - oldEnergy,
		CreditMS:          spec.creditMS,
		LeveledUp:         leveledUp,
		NewBondLevel:      newTier.level,
		UnlockedMilestone: unlocked,
		Message:           spec.defaultMessage,
		Status:            status,
	}
}

// notePetCompanionClickLocked updates subtle bond XP and daily streak when the
// user clicks the desktop pet, returning the updated status for live UI sync
// after releasing a.petRearing.mu. Caller holds a.petRearing.mu.
func (a *App) notePetCompanionClickLocked(packID string, class petClickClass, stageID string, now time.Time) (PetCompanionStatus, bool) {
	var xp int64
	var mood int
	switch class {
	case petClickSingle:
		xp, mood = 2, 2
	case petClickDouble:
		xp, mood = 4, 4
	case petClickMulti:
		xp, mood = 6, 6
	default:
		return PetCompanionStatus{}, false
	}
	p := a.loadPetNurtureProfileLocked(packID, now)
	p.affectionXP += xp
	p.moodScore = clampPetScore(p.moodScore+mood, 0, 100)
	advancePetStreak(&p, now)
	a.savePetNurtureProfileLocked(p, now)
	a.evaluatePetMilestonesLocked(p, stageID, now)
	return a.buildPetCompanionStatusLocked(packID, p, a.petRearing.loaded, now), true
}

// notePetCompanionTaskDone rewards the companion when a task completes and
// pushes the live snapshot to any open settings view.
func (a *App) notePetCompanionTaskDone(now time.Time) {
	if a == nil {
		return
	}
	packID := a.resolveCompanionPackID("")
	a.petRearing.mu.Lock()
	opened := a.petRearing.db == nil
	var loadedMS int64
	if a.petRearing.running && a.petRearing.pack == packID {
		loadedMS = a.petRearing.loaded
	} else {
		loadedMS = a.queryPetRearingLoadedMSLocked(packID)
	}
	p := a.loadPetNurtureProfileLocked(packID, now)
	p.taskAssistCount++
	p.affectionXP += 8
	p.moodScore = clampPetScore(p.moodScore+6, 0, 100)
	advancePetStreak(&p, now)
	a.savePetNurtureProfileLocked(p, now)
	stageID := ""
	if a.petRearing.running && a.petRearing.pack == packID && a.petRearing.announced != "" {
		stageID = a.petRearing.announced
	} else if reg := petpack.EnsureGlobal(); reg != nil {
		if manifest, ok := reg.Get(packID); ok && manifest != nil {
			if st, found := petpack.ActiveRearingStage(manifest.Rearing.Stages, loadedMS); found {
				stageID = st.ID
			}
		}
	}
	a.evaluatePetMilestonesLocked(p, stageID, now)
	status := a.buildPetCompanionStatusLocked(packID, p, loadedMS, now)
	if opened && !a.petRearing.running {
		a.closePetRearingDBLocked()
	}
	a.petRearing.mu.Unlock()
	status.Perf = a.queryPetAnimationPerfSummary()
	a.emitEvent("pet:companion-updated", status)
}

type petCareReactionPlayer interface {
	PlayPetCareReaction(clip, expression, gaze, cue string, holdMS int64)
}

type petAnimationPerfReporter interface {
	PetAnimationPerf() PetAnimationPerfSummary
}

func (a *App) dispatchPetCareReaction(packID, clip, expression, gaze, cue string, holdMS int64) {
	if a == nil {
		return
	}
	fa := a.existingFloatingAssistant()
	if fa == nil {
		return
	}
	fa.mu.Lock()
	win := fa.window
	fa.mu.Unlock()
	if win == nil {
		return
	}
	if clip != "" && !petPackHasClip(packID, clip) {
		clip = "react_click_greet"
		if !petPackHasClip(packID, clip) {
			clip = ""
		}
	}
	if player, ok := win.(petCareReactionPlayer); ok && player != nil {
		player.PlayPetCareReaction(clip, expression, gaze, cue, holdMS)
		return
	}
	if clip != "" {
		if player, ok := win.(interface{ PlayPetClickClip(string) }); ok && player != nil {
			player.PlayPetClickClip(clip)
		}
	}
}

func (a *App) queryPetAnimationPerfSummary() PetAnimationPerfSummary {
	if a == nil {
		return PetAnimationPerfSummary{}
	}
	fa := a.existingFloatingAssistant()
	if fa == nil {
		return PetAnimationPerfSummary{}
	}
	fa.mu.Lock()
	win := fa.window
	fa.mu.Unlock()
	if reporter, ok := win.(petAnimationPerfReporter); ok && reporter != nil {
		return reporter.PetAnimationPerf()
	}
	return PetAnimationPerfSummary{}
}
