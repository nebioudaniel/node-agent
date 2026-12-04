package scheduler

import (
	"math"

	"node-agent/internal/coordinator/registry"
)

func Pick(cands []Candidate, m Model) (string, bool) {
	return PickExcluding(cands, m, nil)
}

func PickExcluding(cands []Candidate, m Model, excluded map[string]bool) (string, bool) {
	bestID := ""
	bestScore := math.Inf(-1)
	have := false
	for _, c := range cands {
		if excluded != nil && excluded[c.ID] {
			continue
		}
		if c.Status != "online" {
			continue
		}
		if c.ActiveTasks >= c.MaxTasks {
			continue
		}
		loaded := contains(c.LoadedModels, m.Name)
		if !loaded && c.AllocatableRAM < m.MinRAMBytes {
			continue
		}
		score := Score(c, m)
		if !have || score > bestScore || (score == bestScore && c.ID < bestID) {
			bestScore = score
			bestID = c.ID
			have = true
		}
	}
	if !have {
		return "", false
	}
	return bestID, true
}

// Score is the ranking function used by Pick. Exporting it lets the chat
// handler log the actual score of the worker it chose without duplicating the
// formula.
func Score(c Candidate, m Model) float64 {
	score := 40*(1-c.CPUPercent/100) - 15*float64(c.ActiveTasks)
	if contains(c.LoadedModels, m.Name) {
		score += 50
	}
	return score
}

type Candidate struct {
	ID             string
	Status         string
	ActiveTasks    int
	MaxTasks       int
	CPUPercent     float64
	AllocatableRAM uint64
	LoadedModels   []string
}

type Model struct {
	Name        string
	MinRAMBytes uint64
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func FromViews(views []registry.View) []Candidate {
	out := make([]Candidate, 0, len(views))
	for _, v := range views {
		maxTasks := 1
		if v.CPUCores >= 8 {
			maxTasks = 2
		}
		out = append(out, Candidate{
			ID:             v.ID,
			Status:         v.Status,
			ActiveTasks:    v.Last.ActiveTasks,
			MaxTasks:       maxTasks,
			CPUPercent:     v.Last.CPUPercent,
			AllocatableRAM: Allocatable(v.Last.RAMAvailableBytes, v.RAMTotalBytes, 0, 80, 0),
			LoadedModels:   v.Last.LoadedModels,
		})
	}
	return out
}
