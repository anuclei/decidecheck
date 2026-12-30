package data

import (
	"sort"
)

// LabelReport is what can be said about a file of labelled rows without
// asking any model. It never says a label is wrong: it says where a person
// should look.
type LabelReport struct {
	Rows int `json:"rows"`
	// Usable rows have a text and a label that is one of the answers.
	Usable int `json:"usable"`

	EmptyText    []string       `json:"rows_without_text,omitempty"`
	EmptyLabel   []string       `json:"rows_without_label,omitempty"`
	UnknownLabel []UnknownLabel `json:"rows_with_a_label_that_is_not_an_answer,omitempty"`
	DuplicateIDs []string       `json:"ids_used_more_than_once,omitempty"`

	// Conflicts are groups of rows with the same text and different labels.
	// At least one label in each group is wrong, whatever any model says.
	Conflicts []Conflict `json:"same_text_different_labels,omitempty"`
	// Copies counts rows that repeat an earlier row, text and label both.
	// Copies make a result look more certain than it is.
	Copies int `json:"exact_copies"`

	Counts []LabelCount `json:"labels"`
	// Missing are answers the question allows that no row has.
	Missing []string `json:"answers_no_row_has,omitempty"`
	// Majority is the most common label and the share of usable rows that
	// carry it: what answering it every time would score.
	Majority      string  `json:"most_common_label"`
	MajorityShare float64 `json:"most_common_share"`
}

// UnknownLabel is a label that is none of the question's answers.
type UnknownLabel struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Conflict is one group of rows with one text and several labels.
type Conflict struct {
	IDs    []string `json:"ids"`
	Labels []string `json:"labels"`
}

// LabelCount is how many usable rows carry one answer.
type LabelCount struct {
	Label string `json:"label"`
	Rows  int    `json:"rows"`
}

// Found reports whether the file has anything a person should fix or review
// before trusting a result from it.
func (r *LabelReport) Found() bool {
	return len(r.EmptyText)+len(r.EmptyLabel)+len(r.UnknownLabel)+len(r.DuplicateIDs)+len(r.Conflicts)+len(r.Missing) > 0 || r.Copies > 0
}

// Usable reports whether a resolved row can be scored.
func Usable(r Row) bool {
	return r.Label != "" && (r.Text != "" || r.State != nil)
}

// CheckLabels examines rows that Resolve has been run on.
func CheckLabels(rows []Row, q Question) *LabelReport {
	rep := &LabelReport{Rows: len(rows)}
	ids := map[string]int{}
	counts := map[string]int{}
	type group struct {
		ids    []string
		labels map[string]bool
		order  []string
		copies int
	}
	byText := map[string]*group{}
	var keys []string
	for _, r := range rows {
		ids[r.ID]++
		if ids[r.ID] == 2 {
			rep.DuplicateIDs = append(rep.DuplicateIDs, r.ID)
		}
		hasText := r.Text != "" || r.State != nil
		switch {
		case !hasText:
			rep.EmptyText = append(rep.EmptyText, r.ID)
		case r.RawLabel == "":
			rep.EmptyLabel = append(rep.EmptyLabel, r.ID)
		case r.Label == "":
			rep.UnknownLabel = append(rep.UnknownLabel, UnknownLabel{ID: r.ID, Label: r.RawLabel})
		}
		if !Usable(r) {
			continue
		}
		rep.Usable++
		counts[r.Label]++
		k := r.Key()
		g := byText[k]
		if g == nil {
			g = &group{labels: map[string]bool{}}
			byText[k] = g
			keys = append(keys, k)
		}
		g.ids = append(g.ids, r.ID)
		if g.labels[r.Label] {
			g.copies++
		} else {
			g.labels[r.Label] = true
			g.order = append(g.order, r.Label)
		}
	}
	for _, k := range keys {
		g := byText[k]
		rep.Copies += g.copies
		if len(g.order) > 1 {
			rep.Conflicts = append(rep.Conflicts, Conflict{IDs: g.ids, Labels: g.order})
		}
	}
	for _, name := range q.Names() {
		rep.Counts = append(rep.Counts, LabelCount{Label: name, Rows: counts[name]})
		if counts[name] == 0 {
			rep.Missing = append(rep.Missing, name)
		}
	}
	// The most common label; ties go to the question's own order.
	best := -1
	for i, c := range rep.Counts {
		if best < 0 || c.Rows > rep.Counts[best].Rows {
			best = i
		}
	}
	if best >= 0 && rep.Usable > 0 {
		rep.Majority = rep.Counts[best].Label
		rep.MajorityShare = float64(rep.Counts[best].Rows) / float64(rep.Usable)
	}
	sort.Strings(rep.DuplicateIDs)
	return rep
}
