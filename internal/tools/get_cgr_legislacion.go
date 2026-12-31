package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alvarosdev/lex-chile-mcp/internal/cgr"
)

// GetCgrLegislacionArgs carries the arguments of the get_cgr_legislacion tool.
type GetCgrLegislacionArgs struct {
	LegislacionID string `json:"legislacion_id" jsonschema:"legislacion id e.g. RZA005691400 or LEN152676316"`
	Part          int    `json:"part,omitempty" jsonschema:"document part to read, starting at 1 (default 1); continue with part=2 when part 1 signals more parts"`
}

// GetCgrLegislacionOutput is the structured content of get_cgr_legislacion.
type GetCgrLegislacionOutput struct {
	LegislacionID     string `json:"legislacion_id"`
	Tipo              string `json:"tipo"`
	Numero            string `json:"numero"`
	Organismo         string `json:"organismo"`
	Materias          string `json:"materias"`
	Texto             string `json:"texto"`
	FechaDoc          string `json:"fecha_documento"`
	FechaPromulgacion string `json:"fecha_promulgacion"`
	FechaPublicacion  string `json:"fecha_publicacion"`
	DLAsociada        string `json:"dl_asociada"`
	Caracter          string `json:"caracter"`
	CharCount         int    `json:"char_count"`
	URL               string `json:"url"`
	PDFURL            string `json:"pdf_url"`
	DocumentPart
}

// RegisterGetCgrLegislacion registers the get_cgr_legislacion tool.
func RegisterGetCgrLegislacion(srv *mcp.Server, client cgr.CgrClient) {
	registerTool(srv, &mcp.Tool{
		Name:        "get_cgr_legislacion",
		Description: "Get a Contraloría legislación entry by its legislacion_id (from search_cgr with source legislacion, e.g. RZA005691400 or LEN152676316). Returns tipo, número, organismo, materias, sanitized texto_, fechas, dl_asociada and caracter with char_count and HTML/PDF URLs for citation. Long documents arrive in parts: follow the range signal with part=2, part=3…",
	}, makeGetCgrLegislacion(client))
}

func makeGetCgrLegislacion(client cgr.CgrClient) mcp.ToolHandlerFor[GetCgrLegislacionArgs, GetCgrLegislacionOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args GetCgrLegislacionArgs) (*mcp.CallToolResult, GetCgrLegislacionOutput, error) {
		if strings.TrimSpace(args.LegislacionID) == "" {
			return errorResult("legislacion_id is required"), GetCgrLegislacionOutput{}, nil
		}
		part, err := checkPart(args.Part)
		if err != nil {
			return errorResult(err.Error()), GetCgrLegislacionOutput{}, nil
		}
		full, err := client.GetLegislacion(ctx, args.LegislacionID)
		if err != nil {
			if errors.Is(err, cgr.ErrLegislacionNotFound) {
				return errorResult(fmt.Sprintf("legislacion not found: legislacion_id %q does not exist", args.LegislacionID)), GetCgrLegislacionOutput{}, nil
			}
			return errorResult(fmt.Sprintf("get cgr legislacion failed: %v", err)), GetCgrLegislacionOutput{}, nil
		}
		view, err := viewPart(args.LegislacionID, full.Texto, part)
		if err != nil {
			return errorResult(err.Error()), GetCgrLegislacionOutput{}, nil
		}
		output := GetCgrLegislacionOutput{
			DocumentPart:  view.DocumentPart,
			LegislacionID: full.DocID,
			Tipo:          full.Tipo,
			Numero:        full.Numero,
			Organismo:     full.Organismo,
			Materias:      full.Materias,
			Texto:         view.text,
			FechaDoc:      full.FechaDoc,
			Caracter:      full.Caracter,
			CharCount:     full.CharCount,

			FechaPromulgacion: full.FechaPromulgacion,
			FechaPublicacion:  full.FechaPublicacion,
			DLAsociada:        full.DLAsociada,
			URL:               full.URL,
			PDFURL:            full.PDFURL,
		}
		text := formatLegislacion(full, view)
		if part > 1 {
			text = view.continuation("Legislación "+full.DocID, "Texto")
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: text},
			},
		}, output, nil
	}
}

func formatLegislacion(l cgr.LegislacionFull, view documentView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s %s", l.Tipo, l.Numero)
	if l.Organismo != "" {
		fmt.Fprintf(&b, " — %s", l.Organismo)
	}
	b.WriteString("\n\n")
	if l.Materias != "" {
		fmt.Fprintf(&b, "**Materias:** %s\n", l.Materias)
	}
	if l.FechaDoc != "" {
		fmt.Fprintf(&b, "**Fecha documento:** %s\n", l.FechaDoc)
	}
	if l.FechaPromulgacion != "" {
		fmt.Fprintf(&b, "**Fecha promulgación:** %s\n", l.FechaPromulgacion)
	}
	if l.FechaPublicacion != "" {
		fmt.Fprintf(&b, "**Fecha publicación:** %s\n", l.FechaPublicacion)
	}
	if l.DLAsociada != "" {
		fmt.Fprintf(&b, "**DL asociada:** %s\n", l.DLAsociada)
	}
	if l.Caracter != "" {
		fmt.Fprintf(&b, "**Carácter:** %s\n", l.Caracter)
	}
	fmt.Fprintf(&b, "**Tamaño:** %s chars\n", humanCount(l.CharCount))
	b.WriteString(view.section("Texto", "Texto sin contenido"))
	b.WriteString("\n---\n**Citación:**\n")
	fmt.Fprintf(&b, "- Visualización: %s\n", l.URL)
	fmt.Fprintf(&b, "- Descarga PDF: %s\n", l.PDFURL)
	return b.String()
}
