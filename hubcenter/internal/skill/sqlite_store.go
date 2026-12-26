package skill

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

const skillCatalogDBName = "skills_catalog.db"

const skillCatalogSchema = `
CREATE TABLE IF NOT EXISTS hub_skills (
	id TEXT PRIMARY KEY,
	skill_id TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	tags_json TEXT NOT NULL DEFAULT '',
	version TEXT NOT NULL DEFAULT '',
	semver TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	trust_level TEXT NOT NULL DEFAULT 'trusted',
	downloads INTEGER NOT NULL DEFAULT 0,
	download_count INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT '',
	visible INTEGER NOT NULL DEFAULT 1,
	rating_sum INTEGER NOT NULL DEFAULT 0,
	rating_count INTEGER NOT NULL DEFAULT 0,
	avg_rating REAL NOT NULL DEFAULT 0,
	price INTEGER NOT NULL DEFAULT 0,
	uploader_id TEXT NOT NULL DEFAULT '',
	uploader_email TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT '',
	fingerprint TEXT NOT NULL DEFAULT '',
	pre_withdrawn_status TEXT NOT NULL DEFAULT '',
	trial_expire_at TEXT NOT NULL DEFAULT '',
	security_labels_json TEXT NOT NULL DEFAULT '',
	permissions_json TEXT NOT NULL DEFAULT '',
	required_env_json TEXT NOT NULL DEFAULT '',
	platforms_json TEXT NOT NULL DEFAULT '',
	requires_gui INTEGER NOT NULL DEFAULT 0,
	source_url TEXT NOT NULL DEFAULT '',
	product_kind TEXT NOT NULL DEFAULT '',
	is_maclaw_app INTEGER NOT NULL DEFAULT 0,
	maclaw_app_count INTEGER NOT NULL DEFAULT 0,
	maclaw_app_entry TEXT NOT NULL DEFAULT '',
	maclaw_app_id TEXT NOT NULL DEFAULT '',
	maclaw_app_name TEXT NOT NULL DEFAULT '',
	maclaw_app_description TEXT NOT NULL DEFAULT '',
	maclaw_app_category TEXT NOT NULL DEFAULT '',
	maclaw_app_icon TEXT NOT NULL DEFAULT '',
	maclaw_app_input_mode TEXT NOT NULL DEFAULT '',
	maclaw_app_output_modes_json TEXT NOT NULL DEFAULT '',
	maclaw_app_definition_sha256 TEXT NOT NULL DEFAULT '',
	maclaw_app_test_evidence_json TEXT NOT NULL DEFAULT '',
	artifact_contract_required INTEGER NOT NULL DEFAULT 0,
	artifact_contract_output_modes_json TEXT NOT NULL DEFAULT '',
	artifact_contract_presentation TEXT NOT NULL DEFAULT '',
	triggers_json TEXT NOT NULL DEFAULT '',
	steps_json TEXT NOT NULL DEFAULT '',
	manifest_json TEXT NOT NULL DEFAULT '',
	agent_skill_md TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_hub_skills_skill_id ON hub_skills(skill_id);
CREATE INDEX IF NOT EXISTS idx_hub_skills_updated ON hub_skills(updated_at DESC, created_at DESC, id ASC);
CREATE INDEX IF NOT EXISTS idx_hub_skills_visible_downloads ON hub_skills(visible, downloads DESC);
CREATE INDEX IF NOT EXISTS idx_hub_skills_uploader ON hub_skills(uploader_email COLLATE NOCASE);
CREATE INDEX IF NOT EXISTS idx_hub_skills_fingerprint ON hub_skills(fingerprint);

CREATE TABLE IF NOT EXISTS hub_skill_files (
	skill_id TEXT NOT NULL,
	file_path TEXT NOT NULL,
	content TEXT NOT NULL,
	PRIMARY KEY (skill_id, file_path),
	FOREIGN KEY (skill_id) REFERENCES hub_skills(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS hub_skill_ratings (
	skill_id TEXT NOT NULL,
	maclaw_id TEXT NOT NULL,
	score INTEGER NOT NULL,
	created_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (skill_id, maclaw_id),
	FOREIGN KEY (skill_id) REFERENCES hub_skills(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS hub_suites (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	version TEXT NOT NULL DEFAULT '',
	author TEXT NOT NULL DEFAULT '',
	license TEXT NOT NULL DEFAULT '',
	tags_json TEXT NOT NULL DEFAULT '',
	source_url TEXT NOT NULL DEFAULT '',
	source_revision TEXT NOT NULL DEFAULT '',
	definition_source TEXT NOT NULL DEFAULT '',
	members_json TEXT NOT NULL DEFAULT '',
	skills_json TEXT NOT NULL DEFAULT '',
	manifest_json TEXT NOT NULL DEFAULT '',
	version_history_json TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT '',
	visible INTEGER NOT NULL DEFAULT 1,
	status TEXT NOT NULL DEFAULT '',
	price INTEGER NOT NULL DEFAULT 0,
	trust_level TEXT NOT NULL DEFAULT '',
	downloads INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS hub_suite_versions (
	suite_id TEXT NOT NULL,
	version_key TEXT NOT NULL,
	version TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT '',
	suite_json TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (suite_id, version_key)
);
`

func openSkillCatalogDB(dir string) (*sql.DB, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, skillCatalogDBName)
	dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if testing.Testing() {
		db.SetMaxIdleConns(0)
	} else {
		db.SetMaxIdleConns(1)
	}
	if _, err := db.Exec(skillCatalogSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func skillBoolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func skillMarshalOpt(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	s := string(b)
	if s == "null" || s == "{}" || s == "[]" {
		return ""
	}
	return s
}

func skillUnmarshalOpt(raw string, dst any) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return
	}
	_ = json.Unmarshal([]byte(raw), dst)
}

func upsertSkillRowTx(tx *sql.Tx, sk *HubSkillFull) error {
	if sk == nil || strings.TrimSpace(sk.ID) == "" {
		return fmt.Errorf("invalid skill")
	}
	_, err := tx.Exec(`INSERT INTO hub_skills(
		id, skill_id, name, description, tags_json, version, semver, author, trust_level,
		downloads, download_count, created_at, updated_at, visible,
		rating_sum, rating_count, avg_rating, price, uploader_id, uploader_email,
		status, fingerprint, pre_withdrawn_status, trial_expire_at,
		security_labels_json, permissions_json, required_env_json, platforms_json,
		requires_gui, source_url, product_kind, is_maclaw_app, maclaw_app_count,
		maclaw_app_entry, maclaw_app_id, maclaw_app_name, maclaw_app_description,
		maclaw_app_category, maclaw_app_icon, maclaw_app_input_mode,
		maclaw_app_output_modes_json, maclaw_app_definition_sha256, maclaw_app_test_evidence_json,
		artifact_contract_required, artifact_contract_output_modes_json, artifact_contract_presentation,
		triggers_json, steps_json, manifest_json, agent_skill_md
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET
		skill_id=excluded.skill_id, name=excluded.name, description=excluded.description,
		tags_json=excluded.tags_json, version=excluded.version, semver=excluded.semver,
		author=excluded.author, trust_level=excluded.trust_level,
		downloads=excluded.downloads, download_count=excluded.download_count,
		created_at=excluded.created_at, updated_at=excluded.updated_at, visible=excluded.visible,
		rating_sum=excluded.rating_sum, rating_count=excluded.rating_count, avg_rating=excluded.avg_rating,
		price=excluded.price, uploader_id=excluded.uploader_id, uploader_email=excluded.uploader_email,
		status=excluded.status, fingerprint=excluded.fingerprint,
		pre_withdrawn_status=excluded.pre_withdrawn_status, trial_expire_at=excluded.trial_expire_at,
		security_labels_json=excluded.security_labels_json, permissions_json=excluded.permissions_json,
		required_env_json=excluded.required_env_json, platforms_json=excluded.platforms_json,
		requires_gui=excluded.requires_gui, source_url=excluded.source_url,
		product_kind=excluded.product_kind, is_maclaw_app=excluded.is_maclaw_app,
		maclaw_app_count=excluded.maclaw_app_count, maclaw_app_entry=excluded.maclaw_app_entry,
		maclaw_app_id=excluded.maclaw_app_id, maclaw_app_name=excluded.maclaw_app_name,
		maclaw_app_description=excluded.maclaw_app_description, maclaw_app_category=excluded.maclaw_app_category,
		maclaw_app_icon=excluded.maclaw_app_icon, maclaw_app_input_mode=excluded.maclaw_app_input_mode,
		maclaw_app_output_modes_json=excluded.maclaw_app_output_modes_json,
		maclaw_app_definition_sha256=excluded.maclaw_app_definition_sha256,
		maclaw_app_test_evidence_json=excluded.maclaw_app_test_evidence_json,
		artifact_contract_required=excluded.artifact_contract_required,
		artifact_contract_output_modes_json=excluded.artifact_contract_output_modes_json,
		artifact_contract_presentation=excluded.artifact_contract_presentation,
		triggers_json=excluded.triggers_json, steps_json=excluded.steps_json,
		manifest_json=excluded.manifest_json, agent_skill_md=excluded.agent_skill_md`,
		sk.ID, sk.SkillID, sk.Name, sk.Description, skillMarshalOpt(sk.Tags), sk.Version, sk.SemVer, sk.Author, sk.TrustLevel,
		sk.Downloads, sk.DownloadCount, sk.CreatedAt, sk.UpdatedAt, skillBoolInt(sk.Visible),
		sk.RatingSum, sk.RatingCount, sk.AvgRating, sk.Price, sk.UploaderID, sk.UploaderEmail,
		sk.Status, sk.Fingerprint, sk.PreWithdrawnStatus, sk.TrialExpireAt,
		skillMarshalOpt(sk.SecurityLabels), skillMarshalOpt(sk.Permissions), skillMarshalOpt(sk.RequiredEnv), skillMarshalOpt(sk.Platforms),
		skillBoolInt(sk.RequiresGUI), sk.SourceURL, sk.ProductKind, skillBoolInt(sk.IsMaclawApp), sk.MaclawAppCount,
		sk.MaclawAppEntry, sk.MaclawAppID, sk.MaclawAppName, sk.MaclawAppDescription,
		sk.MaclawAppCategory, sk.MaclawAppIcon, sk.MaclawAppInputMode,
		skillMarshalOpt(sk.MaclawAppOutputModes), sk.MaclawAppDefinitionSHA256, skillMarshalOpt(sk.MaclawAppTestEvidence),
		skillBoolInt(sk.ArtifactContractRequired), skillMarshalOpt(sk.ArtifactContractOutputModes), sk.ArtifactContractPresentation,
		skillMarshalOpt(sk.Triggers), skillMarshalOpt(sk.Steps), skillMarshalOpt(sk.Manifest), sk.AgentSkillMD)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM hub_skill_files WHERE skill_id = ?`, sk.ID); err != nil {
		return err
	}
	if len(sk.Files) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO hub_skill_files(skill_id, file_path, content) VALUES(?,?,?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for p, content := range sk.Files {
			if _, err := stmt.Exec(sk.ID, p, content); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *SkillStore) dbSaveSkill(sk *HubSkillFull) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := upsertSkillRowTx(tx, sk); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SkillStore) dbUpdateSkillVisibility(id string, visible bool) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	_, err := s.db.Exec(`UPDATE hub_skills SET visible = ? WHERE id = ?`, skillBoolInt(visible), id)
	return err
}

func (s *SkillStore) dbUpdateSkillTrustLevel(id, trustLevel string) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	_, err := s.db.Exec(`UPDATE hub_skills SET trust_level = ? WHERE id = ?`, trustLevel, id)
	return err
}

func (s *SkillStore) dbUpdateSkillStatus(id, status string) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	_, err := s.db.Exec(`UPDATE hub_skills SET status = ? WHERE id = ?`, status, id)
	return err
}

func (s *SkillStore) dbIncrementSkillDownloads(id string, count int) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	_, err := s.db.Exec(`UPDATE hub_skills SET downloads = ?, download_count = ? WHERE id = ?`, count, count, id)
	return err
}

func (s *SkillStore) dbDeleteSkill(id string) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	_, err := s.db.Exec(`DELETE FROM hub_skills WHERE id = ?`, id)
	return err
}

func (s *SkillStore) dbSaveRatingAndMeta(skillID string, rating SkillRating, ratingSum, ratingCount int, avgRating float64) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO hub_skill_ratings(skill_id, maclaw_id, score, created_at) VALUES(?,?,?,?)
		ON CONFLICT(skill_id, maclaw_id) DO UPDATE SET score=excluded.score, created_at=excluded.created_at`,
		skillID, rating.MaclawID, rating.Score, rating.CreatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE hub_skills SET rating_sum=?, rating_count=?, avg_rating=? WHERE id=?`,
		ratingSum, ratingCount, avgRating, skillID); err != nil {
		return err
	}
	return tx.Commit()
}

func upsertSuiteRowTx(tx *sql.Tx, su *SkillSuiteFull) error {
	if su == nil || strings.TrimSpace(su.ID) == "" {
		return fmt.Errorf("invalid suite")
	}
	_, err := tx.Exec(`INSERT INTO hub_suites(
		id, name, description, version, author, license, tags_json, source_url, source_revision,
		definition_source, members_json, skills_json, manifest_json, version_history_json,
		created_at, updated_at, visible, status, price, trust_level, downloads
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(id) DO UPDATE SET
		name=excluded.name, description=excluded.description, version=excluded.version,
		author=excluded.author, license=excluded.license, tags_json=excluded.tags_json,
		source_url=excluded.source_url, source_revision=excluded.source_revision,
		definition_source=excluded.definition_source, members_json=excluded.members_json,
		skills_json=excluded.skills_json, manifest_json=excluded.manifest_json,
		version_history_json=excluded.version_history_json, created_at=excluded.created_at,
		updated_at=excluded.updated_at, visible=excluded.visible, status=excluded.status,
		price=excluded.price, trust_level=excluded.trust_level, downloads=excluded.downloads`,
		su.ID, su.Name, su.Description, su.Version, su.Author, su.License, skillMarshalOpt(su.Tags),
		su.SourceURL, su.SourceRevision, su.DefinitionSource,
		skillMarshalOpt(su.Members), skillMarshalOpt(su.Skills), skillMarshalOpt(su.Manifest),
		skillMarshalOpt(su.VersionHistory), su.CreatedAt, su.UpdatedAt, skillBoolInt(su.Visible),
		su.Status, su.Price, su.TrustLevel, su.Downloads)
	return err
}

func (s *SkillStore) dbSaveSuite(su *SkillSuiteFull) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := upsertSuiteRowTx(tx, su); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SkillStore) dbIncrementSuiteDownloads(id string, count int) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	_, err := s.db.Exec(`UPDATE hub_suites SET downloads = ? WHERE id = ?`, count, id)
	return err
}

func (s *SkillStore) dbSaveSuiteVersion(su SkillSuiteFull) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	b, err := json.Marshal(&su)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO hub_suite_versions(suite_id, version_key, version, updated_at, suite_json) VALUES(?,?,?,?,?)
		ON CONFLICT(suite_id, version_key) DO UPDATE SET version=excluded.version, updated_at=excluded.updated_at, suite_json=excluded.suite_json`,
		su.ID, suiteVersionKey(su.Version), su.Version, su.UpdatedAt, string(b))
	return err
}

func (s *SkillStore) dbLoadSuiteVersion(suiteID, version string) (SkillSuiteFull, error) {
	if s.db == nil {
		return SkillSuiteFull{}, fmt.Errorf("skill catalog db unavailable")
	}
	var raw string
	err := s.db.QueryRow(`SELECT suite_json FROM hub_suite_versions WHERE suite_id=? AND version_key=?`,
		suiteID, suiteVersionKey(version)).Scan(&raw)
	if err != nil {
		return SkillSuiteFull{}, err
	}
	var su SkillSuiteFull
	if err := json.Unmarshal([]byte(raw), &su); err != nil {
		return SkillSuiteFull{}, err
	}
	return su, nil
}

func (s *SkillStore) dbLoadAllSuiteVersions() ([]SkillSuiteFull, error) {
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT suite_json FROM hub_suite_versions ORDER BY suite_id, updated_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SkillSuiteFull
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var su SkillSuiteFull
		if json.Unmarshal([]byte(raw), &su) == nil && su.ID != "" {
			out = append(out, su)
		}
	}
	return out, rows.Err()
}

func (s *SkillStore) dbApplyFullSnapshot(snap *Snapshot) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`DELETE FROM hub_skill_ratings`,
		`DELETE FROM hub_skill_files`,
		`DELETE FROM hub_skills`,
		`DELETE FROM hub_suites`,
		`DELETE FROM hub_suite_versions`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	for i := range snap.Skills {
		if err := upsertSkillRowTx(tx, &snap.Skills[i]); err != nil {
			return err
		}
	}
	for i := range snap.Suites {
		if !validSuiteID(strings.TrimSpace(snap.Suites[i].ID)) {
			continue
		}
		if err := upsertSuiteRowTx(tx, &snap.Suites[i]); err != nil {
			return err
		}
	}
	for _, rev := range snap.SuiteVersions {
		if !validSuiteID(rev.ID) || rev.Version == "" {
			continue
		}
		b, err := json.Marshal(&rev)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO hub_suite_versions(suite_id, version_key, version, updated_at, suite_json) VALUES(?,?,?,?,?)
			ON CONFLICT(suite_id, version_key) DO UPDATE SET version=excluded.version, updated_at=excluded.updated_at, suite_json=excluded.suite_json`,
			rev.ID, suiteVersionKey(rev.Version), rev.Version, rev.UpdatedAt, string(b)); err != nil {
			return err
		}
	}
	for id, items := range snap.Ratings {
		for _, r := range items {
			if r.SkillID == "" {
				r.SkillID = id
			}
			if _, err := tx.Exec(`INSERT INTO hub_skill_ratings(skill_id, maclaw_id, score, created_at) VALUES(?,?,?,?)
				ON CONFLICT(skill_id, maclaw_id) DO UPDATE SET score=excluded.score, created_at=excluded.created_at`,
				r.SkillID, r.MaclawID, r.Score, r.CreatedAt); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *SkillStore) dbApplyDeltaSnapshot(snap *Snapshot) error {
	if s.db == nil {
		return fmt.Errorf("skill catalog db unavailable")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i := range snap.Skills {
		if err := upsertSkillRowTx(tx, &snap.Skills[i]); err != nil {
			return err
		}
	}
	for _, id := range snap.DeletedSkills {
		if _, err := tx.Exec(`DELETE FROM hub_skills WHERE id = ?`, id); err != nil {
			return err
		}
	}
	for i := range snap.Suites {
		if !validSuiteID(strings.TrimSpace(snap.Suites[i].ID)) {
			continue
		}
		if err := upsertSuiteRowTx(tx, &snap.Suites[i]); err != nil {
			return err
		}
	}
	for _, id := range snap.DeletedSuites {
		if _, err := tx.Exec(`DELETE FROM hub_suites WHERE id = ?`, id); err != nil {
			return err
		}
	}
	for _, rev := range snap.SuiteVersions {
		if !validSuiteID(rev.ID) || rev.Version == "" {
			continue
		}
		b, err := json.Marshal(&rev)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO hub_suite_versions(suite_id, version_key, version, updated_at, suite_json) VALUES(?,?,?,?,?)
			ON CONFLICT(suite_id, version_key) DO UPDATE SET version=excluded.version, updated_at=excluded.updated_at, suite_json=excluded.suite_json`,
			rev.ID, suiteVersionKey(rev.Version), rev.Version, rev.UpdatedAt, string(b)); err != nil {
			return err
		}
	}
	for _, key := range snap.DeletedSuiteVersions {
		parts := strings.SplitN(key, "\x1f", 2)
		if len(parts) != 2 || !validSuiteID(parts[0]) || parts[1] == "" {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM hub_suite_versions WHERE suite_id=? AND version_key=?`, parts[0], suiteVersionKey(parts[1])); err != nil {
			return err
		}
	}
	for id, items := range snap.Ratings {
		if _, err := tx.Exec(`DELETE FROM hub_skill_ratings WHERE skill_id = ?`, id); err != nil {
			return err
		}
		for _, r := range items {
			if r.SkillID == "" {
				r.SkillID = id
			}
			if _, err := tx.Exec(`INSERT INTO hub_skill_ratings(skill_id, maclaw_id, score, created_at) VALUES(?,?,?,?)
				ON CONFLICT(skill_id, maclaw_id) DO UPDATE SET score=excluded.score, created_at=excluded.created_at`,
				r.SkillID, r.MaclawID, r.Score, r.CreatedAt); err != nil {
				return err
			}
		}
	}
	for _, id := range snap.DeletedRatings {
		if _, err := tx.Exec(`DELETE FROM hub_skill_ratings WHERE skill_id = ?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SkillStore) dbLoadAllSkills() (map[string]*HubSkillFull, error) {
	rows, err := s.db.Query(`SELECT
		id, skill_id, name, description, tags_json, version, semver, author, trust_level,
		downloads, download_count, created_at, updated_at, visible,
		rating_sum, rating_count, avg_rating, price, uploader_id, uploader_email,
		status, fingerprint, pre_withdrawn_status, trial_expire_at,
		security_labels_json, permissions_json, required_env_json, platforms_json,
		requires_gui, source_url, product_kind, is_maclaw_app, maclaw_app_count,
		maclaw_app_entry, maclaw_app_id, maclaw_app_name, maclaw_app_description,
		maclaw_app_category, maclaw_app_icon, maclaw_app_input_mode,
		maclaw_app_output_modes_json, maclaw_app_definition_sha256, maclaw_app_test_evidence_json,
		artifact_contract_required, artifact_contract_output_modes_json, artifact_contract_presentation,
		triggers_json, steps_json, manifest_json, agent_skill_md
	FROM hub_skills`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]*HubSkillFull)
	for rows.Next() {
		var sk HubSkillFull
		var tagsJSON, secJSON, permJSON, reqEnvJSON, platJSON, outModesJSON, testEvJSON, artModesJSON, trigJSON, stepsJSON, manJSON string
		var visible, reqGUI, isApp, artReq int
		if err := rows.Scan(
			&sk.ID, &sk.SkillID, &sk.Name, &sk.Description, &tagsJSON, &sk.Version, &sk.SemVer, &sk.Author, &sk.TrustLevel,
			&sk.Downloads, &sk.DownloadCount, &sk.CreatedAt, &sk.UpdatedAt, &visible,
			&sk.RatingSum, &sk.RatingCount, &sk.AvgRating, &sk.Price, &sk.UploaderID, &sk.UploaderEmail,
			&sk.Status, &sk.Fingerprint, &sk.PreWithdrawnStatus, &sk.TrialExpireAt,
			&secJSON, &permJSON, &reqEnvJSON, &platJSON,
			&reqGUI, &sk.SourceURL, &sk.ProductKind, &isApp, &sk.MaclawAppCount,
			&sk.MaclawAppEntry, &sk.MaclawAppID, &sk.MaclawAppName, &sk.MaclawAppDescription,
			&sk.MaclawAppCategory, &sk.MaclawAppIcon, &sk.MaclawAppInputMode,
			&outModesJSON, &sk.MaclawAppDefinitionSHA256, &testEvJSON,
			&artReq, &artModesJSON, &sk.ArtifactContractPresentation,
			&trigJSON, &stepsJSON, &manJSON, &sk.AgentSkillMD,
		); err != nil {
			return nil, err
		}
		sk.Visible = visible != 0
		sk.RequiresGUI = reqGUI != 0
		sk.IsMaclawApp = isApp != 0
		sk.ArtifactContractRequired = artReq != 0
		skillUnmarshalOpt(tagsJSON, &sk.Tags)
		skillUnmarshalOpt(secJSON, &sk.SecurityLabels)
		skillUnmarshalOpt(permJSON, &sk.Permissions)
		skillUnmarshalOpt(reqEnvJSON, &sk.RequiredEnv)
		skillUnmarshalOpt(platJSON, &sk.Platforms)
		skillUnmarshalOpt(outModesJSON, &sk.MaclawAppOutputModes)
		if testEvJSON != "" {
			var ev MaclawAppTestEvidence
			if json.Unmarshal([]byte(testEvJSON), &ev) == nil {
				sk.MaclawAppTestEvidence = &ev
			}
		}
		skillUnmarshalOpt(artModesJSON, &sk.ArtifactContractOutputModes)
		skillUnmarshalOpt(trigJSON, &sk.Triggers)
		skillUnmarshalOpt(stepsJSON, &sk.Steps)
		skillUnmarshalOpt(manJSON, &sk.Manifest)
		out[sk.ID] = &sk
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	fRows, err := s.db.Query(`SELECT skill_id, file_path, content FROM hub_skill_files`)
	if err != nil {
		return nil, err
	}
	defer fRows.Close()
	for fRows.Next() {
		var sid, fp, content string
		if err := fRows.Scan(&sid, &fp, &content); err != nil {
			return nil, err
		}
		if sk := out[sid]; sk != nil {
			if sk.Files == nil {
				sk.Files = make(map[string]string)
			}
			sk.Files[fp] = content
		}
	}
	return out, fRows.Err()
}

func (s *SkillStore) dbLoadAllSuites() (map[string]*SkillSuiteFull, error) {
	rows, err := s.db.Query(`SELECT
		id, name, description, version, author, license, tags_json, source_url, source_revision,
		definition_source, members_json, skills_json, manifest_json, version_history_json,
		created_at, updated_at, visible, status, price, trust_level, downloads
	FROM hub_suites`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]*SkillSuiteFull)
	for rows.Next() {
		var su SkillSuiteFull
		var tagsJSON, membersJSON, skillsJSON, manJSON, vhJSON string
		var visible int
		if err := rows.Scan(
			&su.ID, &su.Name, &su.Description, &su.Version, &su.Author, &su.License, &tagsJSON,
			&su.SourceURL, &su.SourceRevision, &su.DefinitionSource,
			&membersJSON, &skillsJSON, &manJSON, &vhJSON,
			&su.CreatedAt, &su.UpdatedAt, &visible, &su.Status, &su.Price, &su.TrustLevel, &su.Downloads,
		); err != nil {
			return nil, err
		}
		su.Visible = visible != 0
		skillUnmarshalOpt(tagsJSON, &su.Tags)
		skillUnmarshalOpt(membersJSON, &su.Members)
		skillUnmarshalOpt(skillsJSON, &su.Skills)
		skillUnmarshalOpt(manJSON, &su.Manifest)
		skillUnmarshalOpt(vhJSON, &su.VersionHistory)
		out[su.ID] = &su
	}
	return out, rows.Err()
}

func (s *SkillStore) dbLoadAllRatings() (map[string][]SkillRating, error) {
	rows, err := s.db.Query(`SELECT skill_id, maclaw_id, score, created_at FROM hub_skill_ratings ORDER BY skill_id, created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]SkillRating)
	for rows.Next() {
		var r SkillRating
		if err := rows.Scan(&r.SkillID, &r.MaclawID, &r.Score, &r.CreatedAt); err != nil {
			return nil, err
		}
		out[r.SkillID] = append(out[r.SkillID], r)
	}
	return out, rows.Err()
}

// migrateLegacyJSONCatalog imports pre-existing scattered .json files into
// SQLite once and renames them to .json.migrated so subsequent startups read
// solely from SQLite.
func (s *SkillStore) migrateLegacyJSONCatalog() {
	if s.db == nil {
		return
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	var migratedPaths []string
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		name := entry.Name()
		fullPath := filepath.Join(s.dir, name)
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		switch {
		case strings.HasPrefix(name, "suite-"):
			var su SkillSuiteFull
			if json.Unmarshal(data, &su) == nil && su.ID != "" {
				if upsertSuiteRowTx(tx, &su) == nil {
					migratedPaths = append(migratedPaths, fullPath)
				}
			}
		case strings.HasSuffix(name, "_ratings.json"):
			var ratings []SkillRating
			if json.Unmarshal(data, &ratings) == nil {
				skillID := strings.TrimSuffix(name, "_ratings.json")
				for _, r := range ratings {
					if r.SkillID == "" {
						r.SkillID = skillID
					}
					_, _ = tx.Exec(`INSERT OR IGNORE INTO hub_skill_ratings(skill_id, maclaw_id, score, created_at) VALUES(?,?,?,?)`,
						r.SkillID, r.MaclawID, r.Score, r.CreatedAt)
				}
				migratedPaths = append(migratedPaths, fullPath)
			}
		default:
			var sk HubSkillFull
			if json.Unmarshal(data, &sk) == nil && sk.ID != "" {
				if sk.TrustLevel == "" || sk.TrustLevel == "unknown" {
					sk.TrustLevel = "trusted"
				}
				if upsertSkillRowTx(tx, &sk) == nil {
					migratedPaths = append(migratedPaths, fullPath)
				}
			}
		}
	}
	if len(migratedPaths) == 0 {
		return
	}
	if err := tx.Commit(); err == nil {
		for _, p := range migratedPaths {
			_ = os.Rename(p, p+".migrated")
		}
	}
}
