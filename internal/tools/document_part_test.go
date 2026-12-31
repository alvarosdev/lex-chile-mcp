package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/alvarosdev/lex-chile-mcp/internal/cgr"
	"github.com/alvarosdev/lex-chile-mcp/internal/outputbudget"
)

// longDocument needs two parts and ends with a recognizable text.
func longDocument() string {
	return strings.Repeat("Considerando el texto de ejemplo.\n\n", outputbudget.MaxContentChars/30) + "FIN DEL DOCUMENTO"
}

func TestEveryGetter_DeliversTheWholeDocumentInParts(t *testing.T) {
	doc := longDocument()
	n := len([]rune(doc))
	cases := []struct {
		tool, arg, id, field, metadata string
		expect                         func(*cgr.MockCgrClient)
	}{
		{"get_cgr_instructivo", "instructivo_id", "IN23N26", "documento_completo", "**Materia:**", func(c *cgr.MockCgrClient) {
			c.EXPECT().GetInstructivo(mock.Anything, "IN23N26").Return(cgr.InstructivoFull{Documento: doc, CharCount: n}, nil)
		}},
		{"get_cgr_contable", "contable_id", "E080961", "texto", "**Tamaño:**", func(c *cgr.MockCgrClient) {
			c.EXPECT().GetContable(mock.Anything, "E080961").Return(cgr.ContableFull{Texto: doc, CharCount: n}, nil)
		}},
		{"get_cgr_auditoria", "auditoria_id", "371/2026", "contenido", "**Tamaño:**", func(c *cgr.MockCgrClient) {
			c.EXPECT().GetAuditoria(mock.Anything, "371/2026").Return(cgr.AuditoriaFull{ContenidoPDF: doc, CharCount: n}, nil)
		}},
		{"get_cgr_consolidado", "consolidado_id", "CIC21/2026", "contenido_extraido", "**Tamaño:**", func(c *cgr.MockCgrClient) {
			c.EXPECT().GetConsolidado(mock.Anything, "CIC21/2026").Return(cgr.ConsolidadoFull{ContenidoExtraido: doc, CharCount: n}, nil)
		}},
		{"get_cgr_cuenta", "cuenta_id", "2982331", "texto", "**Tamaño:**", func(c *cgr.MockCgrClient) {
			c.EXPECT().GetCuenta(mock.Anything, "2982331").Return(cgr.CuentaFull{CuentaSummary: cgr.CuentaSummary{Texto: doc}, CharCount: n}, nil)
		}},
		{"get_cgr_legislacion", "legislacion_id", "RZA005691400", "texto", "**Tamaño:**", func(c *cgr.MockCgrClient) {
			c.EXPECT().GetLegislacion(mock.Anything, "RZA005691400").Return(cgr.LegislacionFull{Texto: doc, CharCount: n}, nil)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			ctx := context.Background()
			client := cgr.NewMockCgrClient(t)
			session := newTestCgrClient(t, ctx, client)
			call := func(part int) (string, map[string]any, bool) {
				res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: map[string]any{tc.arg: tc.id, "part": part}})
				require.NoError(t, err)
				structured, _ := res.StructuredContent.(map[string]any)
				return res.Content[0].(*mcp.TextContent).Text, structured, res.IsError
			}

			text, _, isError := call(-1) // fails before calling the client
			require.True(t, isError)
			require.Contains(t, text, "part must be 1 or greater")

			tc.expect(client)
			text1, part1, isError := call(1)
			require.False(t, isError, text1)
			require.Contains(t, text1, tc.metadata)
			require.Contains(t, text1, "continue with part=2")
			require.NotContains(t, text1, "FIN DEL DOCUMENTO")
			require.Equal(t, float64(n), part1["char_count"], "char_count is the whole document")

			text2, part2, isError := call(2)
			require.False(t, isError, text2)
			require.NotContains(t, text2, tc.metadata)
			require.Contains(t, text2, "FIN DEL DOCUMENTO")
			require.Contains(t, text2, "part 2 of 2")
			require.Equal(t, doc, part1[tc.field].(string)+part2[tc.field].(string), "the parts are the whole document")

			text, _, isError = call(3)
			require.True(t, isError)
			require.Contains(t, text, "part must be between 1 and 2")
			require.Contains(t, text, tc.id)
		})
	}
}

func TestContable_ParteWithoutTextoIsNotAnEmptyDocument(t *testing.T) {
	view, err := viewPart("E1", "", 1)
	require.NoError(t, err)
	full := cgr.ContableFull{ContableSummary: cgr.ContableSummary{DocID: "E1", Parte: "Dar cumplimiento."}}
	text := formatContable(full, view)
	require.Contains(t, text, "Dar cumplimiento.")
	require.NotContains(t, text, "sin contenido")

	full.Parte = ""
	require.Contains(t, formatContable(full, view), "Documento sin contenido")
}
