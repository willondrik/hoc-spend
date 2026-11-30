package load

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/willondrik/hoc-spend/pkg/scraper/types"
)

// MPProfileLoadResult describes the outcome of an additive MP profile load.
type MPProfileLoadResult struct {
	Received       int
	DuplicateInput int
	Existing       int
	Inserted       int
}

// MPProfileEnrichmentResult reports a conservative update from the current
// House member directory to a disclosure-backed MP identity.
type MPProfileEnrichmentResult struct {
	Updated      bool
	FormerMember bool
	Unmatched    bool
	Ambiguous    bool
}

// MPIdentityMerge is one reviewed instruction to merge a duplicate disclosure
// identity into its canonical identity. ExpectedProfileURL is evidence from the
// House member search result; neither identity may already own a profile URL.
type MPIdentityMerge struct {
	CanonicalMPID      int64
	DuplicateMPID      int64
	ExpectedProfileURL string
	Evidence           string
}

// MPIdentityMergeResult describes records moved by ConsolidateMPIdentities.
type MPIdentityMergeResult struct {
	MergedMPs          int
	MovedAffiliations  int
	MergedAffiliations int
	MovedSubjects      int
}

// EnrichMPProfile updates a disclosure-backed MP with House profile data only
// when its normalized name and constituency identify exactly one MP. It writes
// the canonical public House URL to mps.profile_url while retaining
// mps.source_identity as the internal historical disclosure key. A historical
// profile's former-member flag is persisted with its available profile data.
func (l *Loader) EnrichMPProfile(ctx context.Context, profile *types.MPDetails, constituency string) (MPProfileEnrichmentResult, error) {
	result := MPProfileEnrichmentResult{}
	if profile == nil {
		return result, fmt.Errorf("enrich MP profile: profile is nil")
	}
	firstName := strings.TrimSpace(profile.Name.FirstName)
	lastName := strings.TrimSpace(profile.Name.LastName)
	constituency = strings.TrimSpace(constituency)
	profileURL := strings.TrimSpace(profile.ProfileURL)
	if (firstName == "" && lastName == "") || constituency == "" || profileURL == "" {
		return result, fmt.Errorf("enrich MP profile: name, constituency, and public profile URL are required")
	}

	rows, err := l.pool.Query(ctx, `
SELECT mps.id
FROM mps
JOIN people ON people.id = mps.person_id
JOIN mp_affiliations ON mp_affiliations.mp_id = mps.id
WHERE lower(btrim(people.first_name)) = lower($1)
  AND lower(btrim(people.last_name)) = lower($2)
  AND lower(btrim(mp_affiliations.constituency)) = lower($3)
GROUP BY mps.id
ORDER BY mps.id
LIMIT 2`, firstName, lastName, constituency)
	if err != nil {
		return result, fmt.Errorf("enrich MP profile: find disclosure identity: %w", err)
	}
	defer rows.Close()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return result, fmt.Errorf("enrich MP profile: scan disclosure identity: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return result, fmt.Errorf("enrich MP profile: read disclosure identities: %w", err)
	}
	if len(ids) == 0 {
		result.Unmatched = true
		return result, nil
	}
	if len(ids) > 1 {
		result.Ambiguous = true
		return result, nil
	}

	if err := l.enrichMPProfileByID(ctx, ids[0], profile); err != nil {
		return result, err
	}
	result.Updated = true
	result.FormerMember = profile.IsFormerMember
	return result, nil
}

// MPProfilesMissingPublicProfile returns the disclosure identities that need a
// historical House profile lookup. Multiple report-era affiliations are retained
// as candidate constituencies for conservative API-result matching.
func (l *Loader) MPProfilesMissingPublicProfile(ctx context.Context) ([]types.MPProfileBackfillCandidate, error) {
	rows, err := l.pool.Query(ctx, `
SELECT mps.id, people.first_name, people.last_name,
       array_agg(DISTINCT mp_affiliations.constituency ORDER BY mp_affiliations.constituency)
FROM mps
JOIN people ON people.id = mps.person_id
JOIN mp_affiliations ON mp_affiliations.mp_id = mps.id
WHERE mps.profile_url IS NULL
GROUP BY mps.id, people.first_name, people.last_name
ORDER BY people.last_name, people.first_name, mps.id`)
	if err != nil {
		return nil, fmt.Errorf("find MP profiles missing public URL: %w", err)
	}
	defer rows.Close()

	candidates := make([]types.MPProfileBackfillCandidate, 0)
	for rows.Next() {
		var candidate types.MPProfileBackfillCandidate
		if err := rows.Scan(&candidate.MPID, &candidate.Name.FirstName, &candidate.Name.LastName, &candidate.Constituencies); err != nil {
			return nil, fmt.Errorf("scan MP profile backfill candidate: %w", err)
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read MP profile backfill candidates: %w", err)
	}
	return candidates, nil
}

// EnrichMPProfileByID persists a profile for an identity selected by a
// conservative external discovery workflow.
func (l *Loader) EnrichMPProfileByID(ctx context.Context, mpID int64, profile *types.MPDetails) error {
	if mpID <= 0 {
		return fmt.Errorf("enrich MP profile by ID: MP ID is required")
	}
	if profile == nil || strings.TrimSpace(profile.ProfileURL) == "" {
		return fmt.Errorf("enrich MP profile by ID: public profile URL is required")
	}
	return l.enrichMPProfileByID(ctx, mpID, profile)
}

// ConsolidateMPIdentities merges reviewed duplicate disclosure identities while
// retaining every report subject and affiliation. It intentionally leaves the
// duplicate people rows in place because travellers can reference them.
func (l *Loader) ConsolidateMPIdentities(ctx context.Context, merges []MPIdentityMerge) (MPIdentityMergeResult, error) {
	result := MPIdentityMergeResult{}
	if len(merges) == 0 {
		return result, fmt.Errorf("consolidate MP identities: at least one merge is required")
	}
	seenDuplicates := make(map[int64]struct{}, len(merges))
	for _, merge := range merges {
		profileURL, err := url.ParseRequestURI(strings.TrimSpace(merge.ExpectedProfileURL))
		if merge.CanonicalMPID <= 0 || merge.DuplicateMPID <= 0 || merge.CanonicalMPID == merge.DuplicateMPID || err != nil || profileURL.Scheme != "https" || profileURL.Host != "www.ourcommons.ca" {
			return result, fmt.Errorf("consolidate MP identities: canonical ID, distinct duplicate ID, and expected profile URL are required")
		}
		if _, exists := seenDuplicates[merge.DuplicateMPID]; exists {
			return result, fmt.Errorf("consolidate MP identities: duplicate MP ID %d appears more than once", merge.DuplicateMPID)
		}
		seenDuplicates[merge.DuplicateMPID] = struct{}{}
	}

	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("consolidate MP identities: begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // A committed transaction cannot be rolled back.

	type affiliation struct {
		id            int64
		constituency  string
		caucus        string
		province      *string
		effectiveFrom *time.Time
		effectiveTo   *time.Time
	}
	for _, merge := range merges {
		var canonicalProfileURL, duplicateProfileURL *string
		if err := tx.QueryRow(ctx, `SELECT profile_url FROM mps WHERE id = $1 FOR UPDATE`, merge.CanonicalMPID).Scan(&canonicalProfileURL); err != nil {
			return result, fmt.Errorf("consolidate MP identities: lock canonical MP %d: %w", merge.CanonicalMPID, err)
		}
		if err := tx.QueryRow(ctx, `SELECT profile_url FROM mps WHERE id = $1 FOR UPDATE`, merge.DuplicateMPID).Scan(&duplicateProfileURL); err != nil {
			return result, fmt.Errorf("consolidate MP identities: lock duplicate MP %d: %w", merge.DuplicateMPID, err)
		}
		if duplicateProfileURL != nil {
			return result, fmt.Errorf("consolidate MP identities: duplicate MP %d must be unprofiled", merge.DuplicateMPID)
		}
		if canonicalProfileURL != nil && strings.TrimSpace(*canonicalProfileURL) != strings.TrimSpace(merge.ExpectedProfileURL) {
			return result, fmt.Errorf("consolidate MP identities: canonical MP %d profile URL does not match reviewed evidence", merge.CanonicalMPID)
		}

		rows, err := tx.Query(ctx, `
SELECT id, constituency, caucus, province, effective_from, effective_to
FROM mp_affiliations
WHERE mp_id = $1
ORDER BY id`, merge.DuplicateMPID)
		if err != nil {
			return result, fmt.Errorf("consolidate MP identities: read duplicate affiliations for MP %d: %w", merge.DuplicateMPID, err)
		}
		affiliations := make([]affiliation, 0)
		for rows.Next() {
			var item affiliation
			if err := rows.Scan(&item.id, &item.constituency, &item.caucus, &item.province, &item.effectiveFrom, &item.effectiveTo); err != nil {
				rows.Close()
				return result, fmt.Errorf("consolidate MP identities: scan duplicate affiliation: %w", err)
			}
			affiliations = append(affiliations, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return result, fmt.Errorf("consolidate MP identities: read duplicate affiliations: %w", err)
		}
		rows.Close()
		for _, duplicateAffiliation := range affiliations {
			var canonicalAffiliationID int64
			err := tx.QueryRow(ctx, `
SELECT id FROM mp_affiliations
WHERE mp_id = $1 AND constituency = $2 AND caucus = $3
FOR UPDATE`, merge.CanonicalMPID, duplicateAffiliation.constituency, duplicateAffiliation.caucus).Scan(&canonicalAffiliationID)
			if err == pgx.ErrNoRows {
				if _, err := tx.Exec(ctx, `UPDATE mp_affiliations SET mp_id = $2, updated_at = CURRENT_TIMESTAMP WHERE id = $1`, duplicateAffiliation.id, merge.CanonicalMPID); err != nil {
					return result, fmt.Errorf("consolidate MP identities: move affiliation %d: %w", duplicateAffiliation.id, err)
				}
				result.MovedAffiliations++
				continue
			}
			if err != nil {
				return result, fmt.Errorf("consolidate MP identities: find canonical affiliation: %w", err)
			}
			var conflicts int
			if err := tx.QueryRow(ctx, `
SELECT count(*)
FROM report_subjects duplicate_subject
JOIN report_subjects canonical_subject ON canonical_subject.report_id = duplicate_subject.report_id
WHERE duplicate_subject.mp_affiliation_id = $1 AND canonical_subject.mp_affiliation_id = $2`, duplicateAffiliation.id, canonicalAffiliationID).Scan(&conflicts); err != nil {
				return result, fmt.Errorf("consolidate MP identities: check report-subject collision: %w", err)
			}
			if conflicts != 0 {
				return result, fmt.Errorf("consolidate MP identities: affiliation %d would collide with canonical affiliation %d in %d report(s)", duplicateAffiliation.id, canonicalAffiliationID, conflicts)
			}
			tag, err := tx.Exec(ctx, `UPDATE report_subjects SET mp_affiliation_id = $2, updated_at = CURRENT_TIMESTAMP WHERE mp_affiliation_id = $1`, duplicateAffiliation.id, canonicalAffiliationID)
			if err != nil {
				return result, fmt.Errorf("consolidate MP identities: move report subjects: %w", err)
			}
			result.MovedSubjects += int(tag.RowsAffected())
			if _, err := tx.Exec(ctx, `
UPDATE mp_affiliations
SET province = COALESCE(province, $2),
    effective_from = CASE WHEN effective_from IS NULL OR $3::date IS NULL THEN COALESCE(effective_from, $3::date) ELSE LEAST(effective_from, $3::date) END,
    effective_to = CASE WHEN effective_to IS NULL OR $4::date IS NULL THEN COALESCE(effective_to, $4::date) ELSE GREATEST(effective_to, $4::date) END,
    updated_at = CURRENT_TIMESTAMP
WHERE id = $1`, canonicalAffiliationID, duplicateAffiliation.province, duplicateAffiliation.effectiveFrom, duplicateAffiliation.effectiveTo); err != nil {
				return result, fmt.Errorf("consolidate MP identities: merge affiliation ranges: %w", err)
			}
			if _, err := tx.Exec(ctx, `DELETE FROM mp_affiliations WHERE id = $1`, duplicateAffiliation.id); err != nil {
				return result, fmt.Errorf("consolidate MP identities: delete duplicate affiliation: %w", err)
			}
			result.MergedAffiliations++
		}
		if _, err := tx.Exec(ctx, `DELETE FROM mps WHERE id = $1`, merge.DuplicateMPID); err != nil {
			return result, fmt.Errorf("consolidate MP identities: delete duplicate MP %d: %w", merge.DuplicateMPID, err)
		}
		result.MergedMPs++
	}
	if err := tx.Commit(ctx); err != nil {
		return result, fmt.Errorf("consolidate MP identities: commit transaction: %w", err)
	}
	return result, nil
}

func (l *Loader) enrichMPProfileByID(ctx context.Context, mpID int64, profile *types.MPDetails) error {
	hillOffice, err := json.Marshal(profile.Contact.HillOffice)
	if err != nil {
		return fmt.Errorf("enrich MP profile: marshal hill office: %w", err)
	}
	constituencyOffice, err := json.Marshal(profile.Contact.ConstituencyOffice)
	if err != nil {
		return fmt.Errorf("enrich MP profile: marshal constituency office: %w", err)
	}
	roles := profile.Roles
	if roles == nil {
		roles = []string{}
	}
	rolesJSON, err := json.Marshal(roles)
	if err != nil {
		return fmt.Errorf("enrich MP profile: marshal roles: %w", err)
	}

	if _, err := l.pool.Exec(ctx, `
UPDATE mps
SET province = $2,
    profile_url = $3,
    avatar = $4,
    email = $5,
    website = $6,
    hill_office = $7::jsonb,
    constituency_office = $8::jsonb,
    roles = $9::jsonb,
    is_former_member = $10,
    updated_at = CURRENT_TIMESTAMP
WHERE id = $1`, mpID, strings.TrimSpace(profile.Province), strings.TrimSpace(profile.ProfileURL), profile.Avatar,
		strings.TrimSpace(profile.Contact.Email), strings.TrimSpace(profile.Contact.Website),
		string(hillOffice), string(constituencyOffice), string(rolesJSON), profile.IsFormerMember); err != nil {
		return fmt.Errorf("enrich MP profile: update profile: %w", err)
	}
	return nil
}

// InsertNewMPProfiles writes only profiles whose non-empty SourceIdentity is
// not already stored in mps.source_identity. The synthetic source identity is
// separate from the optional current public House profile URL.
func (l *Loader) InsertNewMPProfiles(ctx context.Context, profiles []*types.MPDetails) (MPProfileLoadResult, error) {
	result := MPProfileLoadResult{Received: len(profiles)}
	unique, duplicates, err := uniqueMPProfiles(profiles)
	if err != nil {
		return result, err
	}
	result.DuplicateInput = duplicates
	if len(unique) == 0 {
		return result, nil
	}

	existing, err := l.existingMPSourceIdentities(ctx, unique)
	if err != nil {
		return result, err
	}
	result.Existing = len(existing)

	newProfiles := filterNewMPProfiles(unique, existing)
	if len(newProfiles) == 0 {
		return result, nil
	}

	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("load MP profiles: begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // A committed transaction cannot be rolled back.

	batch := &pgx.Batch{}
	for _, profile := range newProfiles {
		hillOffice, err := json.Marshal(profile.Contact.HillOffice)
		if err != nil {
			return result, fmt.Errorf("load MP source identity %q: marshal hill office: %w", profile.SourceIdentity, err)
		}
		constituencyOffice, err := json.Marshal(profile.Contact.ConstituencyOffice)
		if err != nil {
			return result, fmt.Errorf("load MP source identity %q: marshal constituency office: %w", profile.SourceIdentity, err)
		}
		roles := profile.Roles
		if roles == nil {
			roles = []string{}
		}
		rolesJSON, err := json.Marshal(roles)
		if err != nil {
			return result, fmt.Errorf("load MP source identity %q: marshal roles: %w", profile.SourceIdentity, err)
		}

		// The advisory lock serializes concurrent loads of the same source identity.
		// It prevents an otherwise possible orphan people row when a competing
		// transaction wins the mps.source_identity unique-key race.
		batch.Queue(`
WITH profile_lock AS (
    SELECT pg_advisory_xact_lock(hashtextextended($5, 0))
),
existing_mp AS (
    SELECT id
    FROM mps, profile_lock
    WHERE source_identity = $5
),
inserted_person AS (
    INSERT INTO people (first_name, last_name)
    SELECT $1, $2
    WHERE NOT EXISTS (SELECT 1 FROM existing_mp)
    RETURNING id
)
INSERT INTO mps (
    person_id, province, profile_url, source_identity, avatar, email, website,
    hill_office, constituency_office, roles, is_former_member
)
SELECT id, $3, NULL, $5, $4, $6, $7, $8::jsonb, $9::jsonb, $10::jsonb, $11
FROM inserted_person
ON CONFLICT (source_identity) DO NOTHING`,
			profile.Name.FirstName,
			profile.Name.LastName,
			strings.TrimSpace(profile.Province),
			profile.Avatar,
			profile.SourceIdentity,
			strings.TrimSpace(profile.Contact.Email),
			strings.TrimSpace(profile.Contact.Website),
			string(hillOffice),
			string(constituencyOffice),
			string(rolesJSON),
			profile.IsFormerMember,
		)
	}

	batchResults := tx.SendBatch(ctx, batch)
	for range newProfiles {
		tag, err := batchResults.Exec()
		if err != nil {
			batchResults.Close()
			return result, fmt.Errorf("load MP profiles: insert profile: %w", err)
		}
		result.Inserted += int(tag.RowsAffected())
	}
	if err := batchResults.Close(); err != nil {
		return result, fmt.Errorf("load MP profiles: close insert batch: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return result, fmt.Errorf("load MP profiles: commit transaction: %w", err)
	}

	return result, nil
}

func (l *Loader) existingMPSourceIdentities(ctx context.Context, profiles []*types.MPDetails) (map[string]struct{}, error) {
	identities := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		identities = append(identities, profile.SourceIdentity)
	}

	rows, err := l.pool.Query(ctx, `
SELECT source_identity
FROM mps
WHERE source_identity = ANY($1::text[])`, identities)
	if err != nil {
		return nil, fmt.Errorf("load MP profiles: query existing source identities: %w", err)
	}
	defer rows.Close()

	existing := make(map[string]struct{})
	for rows.Next() {
		var sourceIdentity string
		if err := rows.Scan(&sourceIdentity); err != nil {
			return nil, fmt.Errorf("load MP profiles: scan existing source identity: %w", err)
		}
		existing[sourceIdentity] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load MP profiles: read existing source identities: %w", err)
	}

	return existing, nil
}

func uniqueMPProfiles(profiles []*types.MPDetails) ([]*types.MPDetails, int, error) {
	unique := make([]*types.MPDetails, 0, len(profiles))
	seen := make(map[string]struct{}, len(profiles))
	duplicates := 0

	for index, profile := range profiles {
		if profile == nil {
			return nil, duplicates, fmt.Errorf("load MP profiles: profile at index %d is nil", index)
		}
		profile.SourceIdentity = strings.TrimSpace(profile.SourceIdentity)
		profile.Name.FirstName = strings.TrimSpace(profile.Name.FirstName)
		profile.Name.LastName = strings.TrimSpace(profile.Name.LastName)
		if profile.SourceIdentity == "" {
			return nil, duplicates, fmt.Errorf("load MP profiles: profile at index %d has an empty source identity", index)
		}
		if profile.Name.FirstName == "" && profile.Name.LastName == "" {
			return nil, duplicates, fmt.Errorf("load MP profiles: source identity %q has an empty name", profile.SourceIdentity)
		}
		if _, exists := seen[profile.SourceIdentity]; exists {
			duplicates++
			continue
		}
		seen[profile.SourceIdentity] = struct{}{}
		unique = append(unique, profile)
	}
	// A deterministic lock order avoids deadlocks when concurrent scraper jobs
	// contain overlapping profile batches.
	sort.Slice(unique, func(i, j int) bool {
		return unique[i].SourceIdentity < unique[j].SourceIdentity
	})

	return unique, duplicates, nil
}

func filterNewMPProfiles(profiles []*types.MPDetails, existing map[string]struct{}) []*types.MPDetails {
	newProfiles := make([]*types.MPDetails, 0, len(profiles))
	for _, profile := range profiles {
		if _, found := existing[profile.SourceIdentity]; !found {
			newProfiles = append(newProfiles, profile)
		}
	}
	return newProfiles
}
