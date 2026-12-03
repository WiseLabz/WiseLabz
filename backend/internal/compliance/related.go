package compliance

import "slices"

// RelatedTypes returns the connector types whose entities rule's related
// clauses read, sorted and without duplicates. available lists the connector
// types that exist; an AnyConnectorType clause expands to every one of them
// except the rule's own type.
func RelatedTypes(rule Rule, available []string) []string {
	var types []string
	for _, clause := range rule.Related {
		if clause.ConnectorType != AnyConnectorType {
			types = append(types, clause.ConnectorType)
			continue
		}
		for _, t := range available {
			if t != rule.ConnectorType {
				types = append(types, t)
			}
		}
	}
	slices.Sort(types)
	return slices.Compact(types)
}

// ReadsType reports whether any of rule's related clauses reads entities of
// connectorType, so a new snapshot of that type can change the rule's result.
func ReadsType(rule Rule, connectorType string) bool {
	for _, clause := range rule.Related {
		if clause.ConnectorType == connectorType {
			return true
		}
		if clause.ConnectorType == AnyConnectorType && connectorType != rule.ConnectorType {
			return true
		}
	}
	return false
}
