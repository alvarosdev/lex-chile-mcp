package tools

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/alvarosdev/lex-chile-mcp/internal/cgr"
)

func TestSearchTodos_TextNamesTypeAndGetterOfEachResult(t *testing.T) {
	result := cgr.SearchResponse{
		Results: []cgr.DictamenSummary{
			{Source: "auditoria", DictamenID: "371/2026", NDictamen: "371/2026", Materia: "Quillota"},
			{Source: "web", Materia: "Convenios Biobío", URL: "https://www.contraloria.cl/x"},
		},
		Pagination: cgr.Pagination{Total: 3, Page: 1, PageSize: 20, TotalPages: 1},
		Skipped:    1,
	}
	text := formatSearchCgrResults(result, SearchCgrArgs{Query: "q", Source: "todos"})
	require.Contains(t, text, "[auditoria] 1. 371/2026")
	require.Contains(t, text, "[web] 2. Convenios Biobío")
	require.Contains(t, text, "get_cgr_auditoria")
	require.NotContains(t, text, "get_cgr_dictamen")
	require.Contains(t, text, "1 results of this page could not be read")

	out := buildSearchCgrOutput(result, "todos")
	require.Equal(t, "auditoria", out.Results[0].Source)
	require.Equal(t, "371/2026", out.Results[0].Numero)
	require.Equal(t, "Quillota", out.Results[0].Nombre)
	require.Equal(t, 1, out.Skipped)
}
