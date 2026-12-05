package model

import (
	"encoding/json"
	"fmt"
)

type LocateRelation struct {
	From         LocateRelationEndpoint `json:"from"`
	To           LocateRelationEndpoint `json:"to"`
	Kind         string                 `json:"kind"`
	EvidenceKind string                 `json:"evidence_kind"`
	Site         SourceRef              `json:"site"`
	ExcerptIndex int                    `json:"excerpt_index"`
}

type LocateRelationEndpoint struct {
	Ref           SymbolRef `json:"ref"`
	QualifiedName string    `json:"qualified_name"`
	SourceRef     SourceRef `json:"source_ref"`
}

func decodeLocateRelationJSON(raw json.RawMessage, maxBytes int) (LocateRelation, error) {
	var relation LocateRelation
	if _, err := DecodeIdentityJSON(raw, maxBytes); err != nil {
		return relation, err
	}
	fields, err := scopeObject(raw, []string{"from", "to", "kind", "evidence_kind", "site", "excerpt_index"}, nil)
	if err != nil {
		return relation, err
	}
	if err := json.Unmarshal(raw, &relation); err != nil {
		return LocateRelation{}, err
	}
	switch relation.Kind {
	case "CALLS_DIRECT", "CALLS_INTERFACE", "REFERS_TO":
	default:
		return LocateRelation{}, fmt.Errorf("invalid locate relation kind")
	}
	switch relation.EvidenceKind {
	case "syntax_exact", "type_resolved", "type_possible":
	default:
		return LocateRelation{}, fmt.Errorf("invalid locate relation evidence kind")
	}
	relation.From, err = decodeLocateRelationEndpointJSON(fields["from"], maxBytes)
	if err != nil {
		return LocateRelation{}, err
	}
	relation.To, err = decodeLocateRelationEndpointJSON(fields["to"], maxBytes)
	if err != nil {
		return LocateRelation{}, err
	}
	relation.Site, err = DecodeSourceRefJSON(fields["site"], maxBytes)
	if err != nil {
		return LocateRelation{}, err
	}
	scope := GraphIdentity{
		WorktreeID:   relation.Site.WorktreeID,
		ProfileID:    relation.Site.ProfileID,
		GenerationID: relation.Site.GenerationID,
	}
	for _, endpoint := range []LocateRelationEndpoint{relation.From, relation.To} {
		declaration := endpoint.SourceRef
		if endpoint.Ref.GraphIdentity != scope || declaration.WorktreeID != scope.WorktreeID ||
			declaration.ProfileID != scope.ProfileID || declaration.GenerationID != scope.GenerationID {
			return LocateRelation{}, fmt.Errorf("locate relation endpoint is outside its site scope")
		}
	}
	return relation, nil
}

func decodeLocateRelationEndpointJSON(raw json.RawMessage, maxBytes int) (LocateRelationEndpoint, error) {
	var endpoint LocateRelationEndpoint
	fields, err := scopeObject(raw, []string{"ref", "qualified_name", "source_ref"}, nil)
	if err != nil {
		return endpoint, err
	}
	ref, err := DecodeGraphRefJSON(fields["ref"], maxBytes)
	if err != nil {
		return endpoint, err
	}
	symbol, ok := ref.(*SymbolRef)
	if !ok {
		return endpoint, fmt.Errorf("locate relation endpoint requires a symbol ref")
	}
	if err := json.Unmarshal(fields["qualified_name"], &endpoint.QualifiedName); err != nil {
		return LocateRelationEndpoint{}, err
	}
	if !stringAtMost(endpoint.QualifiedName, 2048) {
		return LocateRelationEndpoint{}, fmt.Errorf("invalid locate relation qualified name")
	}
	endpoint.Ref = *symbol
	endpoint.SourceRef, err = DecodeSourceRefJSON(fields["source_ref"], maxBytes)
	if err != nil {
		return LocateRelationEndpoint{}, err
	}
	return endpoint, nil
}
