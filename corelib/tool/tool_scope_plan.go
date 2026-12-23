package tool

import (
	"sort"
	"strings"
)

// ToolScopePlanFromToolPlan projects an immutable planner decision into the
// name based shape consumed by RouteForScopePlan.  The projection is a
// compatibility boundary only: names come from trusted PlannedSelection
// records and never from user text, classifier output, or a mutable registry.
//
// Requires contains both ordinary selection IDs and host-only confirmation
// IDs.  Confirmation facts are deliberately excluded from the tool scope;
// they are satisfied by the approval path and are not provider dependencies.
// ArtifactDependencies are included as edges as well, so a future caller
// cannot accidentally validate a surface that renders a consumer without its
// producer in the same admitted closure.
func ToolScopePlanFromToolPlan(plan ToolPlan, scopeID string, maxSelections int) ToolScopePlan {
	scope := ToolScopePlan{
		ScopeID:           strings.TrimSpace(scopeID),
		ScopeVersion:      plan.CatalogGeneration,
		CatalogDigest:     strings.TrimSpace(plan.CatalogDigest),
		CatalogGeneration: plan.CatalogGeneration,
		Dependencies:      make(map[string][]string),
		DisabledReasons:   make(map[string]string),
		MaxSelections:     maxSelections,
	}
	selectionByID := make(map[string]PlannedSelection, len(plan.Selections))
	adapterNames := make(map[string]bool, len(plan.Selections))
	for _, selection := range plan.Selections {
		id := strings.TrimSpace(selection.ID)
		adapter := strings.TrimSpace(selection.AdapterName)
		if id != "" {
			selectionByID[id] = selection
		}
		if adapter != "" {
			adapterNames[adapter] = true
		}
	}
	for name := range adapterNames {
		scope.AllowedNames = append(scope.AllowedNames, name)
	}
	sort.Strings(scope.AllowedNames)

	selectionGraphAcyclic := toolPlanSelectionsAcyclic(plan.Selections, selectionByID)

	// A name is a required root when at least one selected occurrence of that
	// adapter has no in-plan dependency.  Repeated selections may share an
	// adapter, so roots are unioned by adapter name rather than by selection ID.
	rootNames := make(map[string]bool, len(adapterNames))
	for _, selection := range plan.Selections {
		adapter := strings.TrimSpace(selection.AdapterName)
		if adapter == "" {
			continue
		}
		hasToolDependency := false
		for _, requirement := range selection.Requires {
			requirement = strings.TrimSpace(requirement)
			if requirement == "" || strings.HasPrefix(requirement, "confirmation:") {
				continue
			}
			if reqSel, ok := selectionByID[requirement]; ok {
				if reqAdapter := strings.TrimSpace(reqSel.AdapterName); reqAdapter != "" {
					hasToolDependency = true
					addScopeDependencyChecked(scope.Dependencies, adapter, reqAdapter, selectionGraphAcyclic)
					continue
				}
			}
			// A host may already express an edge using an adapter name. For an
			// unknown requirement retain the literal value as an unadmitted edge;
			// RouteForScopePlan will report dependency_not_admitted instead of
			// silently treating the malformed requirement as a root.
			hasToolDependency = true
			addScopeDependencyChecked(scope.Dependencies, adapter, requirement, selectionGraphAcyclic)
		}
		for _, dependency := range selection.ArtifactDependencies {
			producerID := strings.TrimSpace(dependency.ProducerSelection)
			producer, producerKnown := selectionByID[producerID]
			producerAdapter := strings.TrimSpace(producer.AdapterName)
			if producerKnown && producerAdapter != "" {
				hasToolDependency = true
				addScopeDependencyChecked(scope.Dependencies, adapter, producerAdapter, selectionGraphAcyclic)
				continue
			}
			// Do not silently drop a required artifact edge when its producer
			// selection is absent or malformed. Preserve the trusted identifier
			// as an unadmitted dependency so the scope router reports an explicit
			// closure failure before publication.
			if producerID != "" {
				hasToolDependency = true
				addScopeDependencyChecked(scope.Dependencies, adapter, producerID, selectionGraphAcyclic)
			} else if strings.TrimSpace(dependency.ArtifactID) != "" {
				// Host-bound input: the planner committed a trusted pre-existing
				// artifact (ArtifactID/Artifact binding, see trustedArtifactDependency)
				// instead of an in-plan producer. Execution resolves it via
				// consumeTrustedInput, so no in-plan closure edge applies and the
				// consumer stays a root. Only a required dependency with neither
				// producer nor committed artifact is a genuine closure failure.
			} else if dependency.Contract.Required {
				hasToolDependency = true
				addScopeDependencyChecked(scope.Dependencies, adapter, "artifact_producer_required", selectionGraphAcyclic)
			}
		}
		if !hasToolDependency {
			rootNames[adapter] = true
		}
	}
	for name := range rootNames {
		scope.RequiredNames = append(scope.RequiredNames, name)
	}
	sort.Strings(scope.RequiredNames)
	for name, dependencies := range scope.Dependencies {
		sort.Strings(dependencies)
		scope.Dependencies[name] = dependencies
	}
	return scope
}

func addScopeDependencyChecked(dependencies map[string][]string, name, dependency string, avoidProjectionCycle bool) {
	name, dependency = strings.TrimSpace(name), strings.TrimSpace(dependency)
	if name == "" || dependency == "" || name == dependency {
		return
	}
	for _, existing := range dependencies[name] {
		if existing == dependency {
			return
		}
	}
	// When the underlying SelectionID DAG is acyclic (for example s1(bash) ->
	// s2(read_file) -> s3(bash)), collapsing repeated adapters into one node
	// would introduce a synthetic cycle in the projected adapter graph. Skip
	// only the projection back-edge while preserving real selection-level cycles.
	if avoidProjectionCycle && scopeDependencyReaches(dependencies, dependency, name) {
		return
	}
	dependencies[name] = append(dependencies[name], dependency)
}

func scopeDependencyReaches(dependencies map[string][]string, start, target string) bool {
	if start == target {
		return true
	}
	visited := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, next := range dependencies[current] {
			if next == target {
				return true
			}
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	return false
}

func toolPlanSelectionsAcyclic(selections []PlannedSelection, selectionByID map[string]PlannedSelection) bool {
	const (
		unseen uint8 = iota
		active
		done
	)
	state := make(map[string]uint8, len(selections))
	var visit func(string) bool
	visit = func(id string) bool {
		switch state[id] {
		case done:
			return true
		case active:
			return false
		}
		sel, ok := selectionByID[id]
		if !ok {
			return true
		}
		state[id] = active
		for _, req := range sel.Requires {
			req = strings.TrimSpace(req)
			if req == "" || strings.HasPrefix(req, "confirmation:") {
				continue
			}
			if _, exists := selectionByID[req]; exists && !visit(req) {
				return false
			}
		}
		for _, dep := range sel.ArtifactDependencies {
			prod := strings.TrimSpace(dep.ProducerSelection)
			if prod == "" {
				continue
			}
			if _, exists := selectionByID[prod]; exists && !visit(prod) {
				return false
			}
		}
		state[id] = done
		return true
	}
	for _, sel := range selections {
		id := strings.TrimSpace(sel.ID)
		if id == "" {
			continue
		}
		if !visit(id) {
			return false
		}
	}
	return true
}
