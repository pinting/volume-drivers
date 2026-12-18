package main

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const DefaultCSVPath = "similarities.csv"

// CSVHeaders defines the canonical column order for similarities.csv.
// The first three columns form the composite primary key of each similarity.
var CSVHeaders = []string{
	"similarity_hash",
	"target_commit",
	"ref_commit",
	"target_project",
	"target_file",
	"target_lines",
	"target_eff_license",
	"target_header_license",
	"ref_project",
	"ref_file",
	"ref_lines",
	"ref_eff_license",
	"ref_header_license",
	"verdict",
	"compat",
	"sim_tokens",
	"exact_pct",
	"content_pct",
	"lit_pct",
	"id_exact_pct",
	"id_map_pct",
	"calls",
	"review",
	"okay",
}

// SimilarityKey uniquely identifies a similarity finding across two repository commits.
type SimilarityKey struct {
	SimilarityHash string
	TargetCommit   string
	RefCommit      string
}

// CSVSyncResult summarizes a non-overwriting merge into similarities.csv.
type CSVSyncResult struct {
	Path              string
	TotalInRun        int
	ExistingPreserved int
	Added             int
	TotalRows         int
	ReviewedTotal     int
	OkayTrueTotal     int
	OkayFalseTotal    int
	UnreviewedTotal   int
}

// CSVRecord represents one parsed row from similarities.csv for reporting/inspection.
type CSVRecord struct {
	Key           SimilarityKey
	TargetProject string
	TargetFile    string
	TargetLines   string
	TargetEffLic  string
	RefProject    string
	RefFile       string
	RefLines      string
	RefEffLic     string
	Verdict       string
	Compat        string
	SimTokens     string
	ExactPct      string
	Review        string
	Okay          string
}

func normalizeLineEndings(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// ComputeSimilarityHash returns a deterministic SHA-256 hex digest identifying a
// matched similarity by project names, relative paths, line ranges, and code slices.
func ComputeSimilarityHash(
	targetProject, targetFile string, t1, t2 int, targetCode string,
	refProject, refFile string, r1, r2 int, refCode string,
) string {
	h := sha256.New()
	writeField := func(name, value string) {
		fmt.Fprintf(h, "%s:%d:%s\n", name, len(value), value)
	}
	writeField("v", "1")
	writeField("target_project", targetProject)
	writeField("target_file", targetFile)
	writeField("target_lines", fmt.Sprintf("%d-%d", t1, t2))
	writeField("target_code", normalizeLineEndings(targetCode))
	writeField("ref_project", refProject)
	writeField("ref_file", refFile)
	writeField("ref_lines", fmt.Sprintf("%d-%d", r1, r2))
	writeField("ref_code", normalizeLineEndings(refCode))
	return hex.EncodeToString(h.Sum(nil))
}

// ComputeMatchSimilarityHash reads the matched code slices for m and computes its
// deterministic similarity hash.
func ComputeMatchSimilarityHash(tgt, ref *Project, m Match) (string, error) {
	tRel, _ := resolveFileDisplay(tgt, m.TPath)
	rRel, _ := resolveFileDisplay(ref, m.RPath)
	tSrc, err := readFileLines(m.TPath, m.T1, m.T2)
	if err != nil {
		return "", fmt.Errorf("read target slice %s:%d-%d: %w", m.TPath, m.T1, m.T2, err)
	}
	rSrc, err := readFileLines(m.RPath, m.R1, m.R2)
	if err != nil {
		return "", fmt.Errorf("read ref slice %s:%d-%d: %w", m.RPath, m.R1, m.R2, err)
	}
	return ComputeSimilarityHash(tgt.Name, tRel, m.T1, m.T2, tSrc, ref.Name, rRel, m.R1, m.R2, rSrc), nil
}

// PopulateSimilarityHashes computes and stores SimilarityHash on every match in reports.
func PopulateSimilarityHashes(reports []PairReport) error {
	for ri := range reports {
		tgt, ref := reports[ri].Pair.Target, reports[ri].Pair.Ref
		for mi := range reports[ri].Matches {
			if reports[ri].Matches[mi].SimilarityHash != "" {
				continue
			}
			hash, err := ComputeMatchSimilarityHash(tgt, ref, reports[ri].Matches[mi])
			if err != nil {
				return err
			}
			reports[ri].Matches[mi].SimilarityHash = hash
		}
	}
	return nil
}

func headerIndexMap(header []string) map[string]int {
	idx := make(map[string]int, len(header))
	for i, col := range header {
		idx[strings.TrimSpace(col)] = i
	}
	return idx
}

func cellAt(row []string, idx map[string]int, col string) string {
	i, ok := idx[col]
	if !ok || i < 0 || i >= len(row) {
		return ""
	}
	return row[i]
}

func readExistingCSV(csvPath string) (header []string, rows [][]string, existed bool, migrated bool, err error) {
	f, err := os.Open(csvPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return append([]string(nil), CSVHeaders...), nil, false, false, nil
		}
		return nil, nil, false, false, err
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	hdr, err := r.Read()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return append([]string(nil), CSVHeaders...), nil, true, true, nil
		}
		return nil, nil, true, false, fmt.Errorf("read CSV header %s: %w", csvPath, err)
	}

	idx := headerIndexMap(hdr)
	for _, req := range []string{"similarity_hash", "target_commit", "ref_commit", "review"} {
		if _, ok := idx[req]; !ok {
			return nil, nil, true, false, fmt.Errorf("existing CSV %s missing required column %q", csvPath, req)
		}
	}
	needOkayCol := false
	if _, ok := idx["okay"]; !ok {
		hdr = append(hdr, "okay")
		needOkayCol = true
	}

	var existing [][]string
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, true, false, fmt.Errorf("read CSV row %s: %w", csvPath, err)
		}
		if len(rec) == 0 {
			continue
		}
		if needOkayCol {
			rec = append(rec, "")
		}
		existing = append(existing, rec)
	}
	return hdr, existing, true, needOkayCol, nil
}

func matchToFieldMap(tgt, ref *Project, m Match) map[string]string {
	tRel, tSPDX := resolveFileDisplay(tgt, m.TPath)
	rRel, rSPDX := resolveFileDisplay(ref, m.RPath)

	litStr := "n/a"
	if m.Stats.LitPct >= 0 {
		litStr = strconv.Itoa(m.Stats.LitPct)
	}

	return map[string]string{
		"similarity_hash":       m.SimilarityHash,
		"target_commit":         tgt.CommitHash,
		"ref_commit":            ref.CommitHash,
		"target_project":        tgt.Name,
		"target_file":           tRel,
		"target_lines":          fmt.Sprintf("%d-%d", m.T1, m.T2),
		"target_eff_license":    m.EffTargetLic.String(),
		"target_header_license": tSPDX,
		"ref_project":           ref.Name,
		"ref_file":              rRel,
		"ref_lines":             fmt.Sprintf("%d-%d", m.R1, m.R2),
		"ref_eff_license":       m.EffRefLic.String(),
		"ref_header_license":    rSPDX,
		"verdict":               m.Stats.Verdict.String(),
		"compat":                m.Compat.String(),
		"sim_tokens":            strconv.Itoa(m.SimTokens),
		"exact_pct":             strconv.Itoa(m.Stats.ExactPct),
		"content_pct":           strconv.Itoa(m.Stats.ContentPct),
		"lit_pct":               litStr,
		"id_exact_pct":          strconv.Itoa(m.Stats.IDExactPct),
		"id_map_pct":            strconv.Itoa(m.Stats.IDMapPct),
		"calls":                 fmt.Sprintf("%d/%d", m.Stats.CallExact, m.Stats.CallTotal),
		"review":                "",
		"okay":                  "",
	}
}

func formatRowForHeader(header []string, fields map[string]string) []string {
	row := make([]string, len(header))
	for i, col := range header {
		row[i] = fields[strings.TrimSpace(col)]
	}
	return row
}

func writeCSVAtomic(csvPath string, header []string, rows [][]string) error {
	dir := filepath.Dir(csvPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	tmp, err := os.CreateTemp(dir, ".similarities-*.csv.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	w := csv.NewWriter(tmp)
	if err := w.Write(header); err != nil {
		_ = tmp.Close()
		return err
	}
	for _, row := range rows {
		if err := w.Write(row); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, csvPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// MergeSimilaritiesCSV merges newly discovered matches into csvPath using the
// composite 3-hash key (similarity_hash, target_commit, ref_commit).
// Existing rows are never overwritten; only unseen keys are appended with an empty review column.
func MergeSimilaritiesCSV(csvPath string, reports []PairReport) (CSVSyncResult, error) {
	if err := PopulateSimilarityHashes(reports); err != nil {
		return CSVSyncResult{}, err
	}

	header, existingRows, existed, migrated, err := readExistingCSV(csvPath)
	if err != nil {
		return CSVSyncResult{}, err
	}
	idx := headerIndexMap(header)

	seen := make(map[SimilarityKey]bool, len(existingRows))
	for _, row := range existingRows {
		k := SimilarityKey{
			SimilarityHash: cellAt(row, idx, "similarity_hash"),
			TargetCommit:   cellAt(row, idx, "target_commit"),
			RefCommit:      cellAt(row, idx, "ref_commit"),
		}
		seen[k] = true
	}

	res := CSVSyncResult{Path: csvPath}
	var newRows [][]string

	for _, rep := range reports {
		tgt, ref := rep.Pair.Target, rep.Pair.Ref
		for _, m := range rep.Matches {
			res.TotalInRun++
			key := SimilarityKey{
				SimilarityHash: m.SimilarityHash,
				TargetCommit:   tgt.CommitHash,
				RefCommit:      ref.CommitHash,
			}
			if seen[key] {
				res.ExistingPreserved++
				continue
			}
			seen[key] = true
			fields := matchToFieldMap(tgt, ref, m)
			newRows = append(newRows, formatRowForHeader(header, fields))
			res.Added++
		}
	}

	allRows := existingRows
	if len(newRows) > 0 {
		allRows = append(append([][]string(nil), existingRows...), newRows...)
	}

	// Only write when creating the CSV for the first time, migrating missing columns,
	// or appending new rows. If the file already exists with no changes, leave it untouched.
	if !existed || migrated || len(newRows) > 0 {
		if err := writeCSVAtomic(csvPath, header, allRows); err != nil {
			return CSVSyncResult{}, err
		}
	}

	res.TotalRows = len(allRows)
	for _, row := range allRows {
		rev := strings.TrimSpace(cellAt(row, idx, "review"))
		okVal := strings.ToLower(strings.TrimSpace(cellAt(row, idx, "okay")))
		if rev == "" || (okVal != "true" && okVal != "false") {
			res.UnreviewedTotal++
		} else {
			res.ReviewedTotal++
			if okVal == "true" {
				res.OkayTrueTotal++
			} else {
				res.OkayFalseTotal++
			}
		}
	}
	return res, nil
}

// ReadUnreviewedCSV returns all rows in csvPath whose review or okay column is empty/unset,
// along with the total number of rows in the database.
func ReadUnreviewedCSV(csvPath string) (unreviewed []CSVRecord, total int, err error) {
	header, rows, existed, _, err := readExistingCSV(csvPath)
	if err != nil {
		return nil, 0, err
	}
	if !existed {
		return nil, 0, fmt.Errorf("CSV file not found: %s", csvPath)
	}
	idx := headerIndexMap(header)
	total = len(rows)

	for _, row := range rows {
		rev := strings.TrimSpace(cellAt(row, idx, "review"))
		okVal := strings.ToLower(strings.TrimSpace(cellAt(row, idx, "okay")))
		if rev != "" && (okVal == "true" || okVal == "false") {
			continue
		}
		unreviewed = append(unreviewed, CSVRecord{
			Key: SimilarityKey{
				SimilarityHash: cellAt(row, idx, "similarity_hash"),
				TargetCommit:   cellAt(row, idx, "target_commit"),
				RefCommit:      cellAt(row, idx, "ref_commit"),
			},
			TargetProject: cellAt(row, idx, "target_project"),
			TargetFile:    cellAt(row, idx, "target_file"),
			TargetLines:   cellAt(row, idx, "target_lines"),
			TargetEffLic:  cellAt(row, idx, "target_eff_license"),
			RefProject:    cellAt(row, idx, "ref_project"),
			RefFile:       cellAt(row, idx, "ref_file"),
			RefLines:      cellAt(row, idx, "ref_lines"),
			RefEffLic:     cellAt(row, idx, "ref_eff_license"),
			Verdict:       cellAt(row, idx, "verdict"),
			Compat:        cellAt(row, idx, "compat"),
			SimTokens:     cellAt(row, idx, "sim_tokens"),
			ExactPct:      cellAt(row, idx, "exact_pct"),
			Review:        rev,
			Okay:          okVal,
		})
	}
	return unreviewed, total, nil
}
