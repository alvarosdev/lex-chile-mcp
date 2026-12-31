package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alvarosdev/lex-chile-mcp/internal/cgr"
)

// GetCgrAuditoriaArgs carries the arguments of the get_cgr_auditoria tool.
type GetCgrAuditoriaArgs struct {
	AuditoriaID string `json:"auditoria_id" jsonschema:"auditoria id e.g. 371/2026 or 371N26; 371/2019@<key> when the error lists several audits with that number"`
	Part        int    `json:"part,omitempty" jsonschema:"document part to read, starting at 1 (default 1); continue with part=2 when part 1 signals more parts"`
}

// GetCgrAuditoriaOutput is the structured content of get_cgr_auditoria.
type GetCgrAuditoriaOutput struct {
	AuditoriaID   string `json:"auditoria_id"`
	Numero        string `json:"numero"`
	Nombre        string `json:"nombre"`
	Tipo          string `json:"tipo"`
	Objetivo      string `json:"objetivo"`
	Conclusiones  string `json:"conclusiones"`
	Universo      string `json:"universo"`
	Muestra       string `json:"muestra"`
	Destinatarios string `json:"destinatarios"`
	Servicio      string `json:"servicio"`
	UnidadCgr     string `json:"unidad_cgr"`
	FechaDoc      string `json:"fecha_documento"`
	PDFURL        string `json:"pdf_url"`
	Contenido     string `json:"contenido"`
	CharCount     int    `json:"char_count"`
	Truncated     bool   `json:"truncated"`
	DocumentPart
}

// RegisterGetCgrAuditoria registers the get_cgr_auditoria tool.
func RegisterGetCgrAuditoria(srv *mcp.Server, client cgr.CgrClient) {
	registerTool(srv, &mcp.Tool{
		Name:        "get_cgr_auditoria",
		Description: "Get a Contraloría auditoría informe by its auditoria_id (e.g. 371/2026 or 371N26). Returns metadata (número, nombre, tipo, objetivo, conclusiones, universo, muestra, destinatarios, servicio, unidad_cgr, fecha_documento) and sanitized contenido_pdf with char_count, truncated flag (more parts remain) and PDF URL. Long documents arrive in parts: follow the range signal with part=2, part=3…",
	}, makeGetCgrAuditoria(client))
}

func makeGetCgrAuditoria(client cgr.CgrClient) mcp.ToolHandlerFor[GetCgrAuditoriaArgs, GetCgrAuditoriaOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args GetCgrAuditoriaArgs) (*mcp.CallToolResult, GetCgrAuditoriaOutput, error) {
		trimmed := strings.TrimSpace(args.AuditoriaID)
		if trimmed == "" {
			return errorResult("auditoria_id is required"), GetCgrAuditoriaOutput{}, nil
		}
		part, err := checkPart(args.Part)
		if err != nil {
			return errorResult(err.Error()), GetCgrAuditoriaOutput{}, nil
		}
		full, err := client.GetAuditoria(ctx, trimmed)
		if err != nil {
			if errors.Is(err, cgr.ErrAuditoriaNotFound) {
				return errorResult(fmt.Sprintf("auditoria not found: auditoria_id %q does not exist", trimmed)), GetCgrAuditoriaOutput{}, nil
			}
			return errorResult(fmt.Sprintf("get cgr auditoria failed: %v", err)), GetCgrAuditoriaOutput{}, nil
		}
		view, err := viewPart(args.AuditoriaID, full.ContenidoPDF, part)
		if err != nil {
			return errorResult(err.Error()), GetCgrAuditoriaOutput{}, nil
		}
		output := GetCgrAuditoriaOutput{
			DocumentPart:  view.DocumentPart,
			AuditoriaID:   full.DocID,
			Numero:        full.Numero,
			Nombre:        full.Nombre,
			Tipo:          full.Tipo,
			Objetivo:      full.Objetivo,
			Conclusiones:  full.Conclusiones,
			Universo:      full.Universo,
			Muestra:       full.Muestra,
			Destinatarios: full.Destinatarios,
			Servicio:      full.Servicio,
			UnidadCgr:     full.UnidadCgr,
			FechaDoc:      full.FechaDoc,
			PDFURL:        full.PDF,
			Contenido:     view.text,
			CharCount:     full.CharCount,
			Truncated:     view.Part < view.TotalParts,
		}
		text := formatAuditoria(full, view)
		if part > 1 {
			text = view.continuation("Auditoría "+full.DocID, "Contenido")
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: text},
			},
		}, output, nil
	}
}

func formatAuditoria(a cgr.AuditoriaFull, view documentView) string {
	var b strings.Builder
	id := a.DocID
	if id == "" {
		id = a.Numero
	}
	fmt.Fprintf(&b, "# Auditoría %s", id)
	if a.Nombre != "" {
		fmt.Fprintf(&b, " — %s", a.Nombre)
	}
	if a.FechaDoc != "" {
		fmt.Fprintf(&b, " (%s)", a.FechaDoc)
	}
	b.WriteString("\n\n")
	if a.Numero != "" {
		fmt.Fprintf(&b, "**Número:** %s\n", a.Numero)
	}
	if a.Tipo != "" {
		fmt.Fprintf(&b, "**Tipo:** %s\n", a.Tipo)
	}
	if a.Servicio != "" {
		fmt.Fprintf(&b, "**Servicio:** %s\n", a.Servicio)
	}
	if a.UnidadCgr != "" {
		fmt.Fprintf(&b, "**Unidad CGR:** %s\n", a.UnidadCgr)
	}
	if a.FechaDoc != "" {
		fmt.Fprintf(&b, "**Fecha:** %s\n", a.FechaDoc)
	}
	fmt.Fprintf(&b, "**Tamaño:** %s chars\n", humanCount(a.CharCount))
	if a.Objetivo != "" {
		fmt.Fprintf(&b, "\n## Objetivo\n\n%s\n", a.Objetivo)
	}
	if a.Universo != "" {
		fmt.Fprintf(&b, "\n**Universo:** %s\n", a.Universo)
	}
	if a.Muestra != "" {
		fmt.Fprintf(&b, "\n**Muestra:** %s\n", a.Muestra)
	}
	if a.Conclusiones != "" {
		fmt.Fprintf(&b, "\n## Conclusiones\n\n%s\n", a.Conclusiones)
	}
	if a.Destinatarios != "" {
		fmt.Fprintf(&b, "\n**Destinatarios:** %s\n", a.Destinatarios)
	}
	b.WriteString(view.section("Contenido", "Contenido sin texto extraído"))
	if a.PDF != "" {
		b.WriteString("\n---\n**PDF:**\n")
		fmt.Fprintf(&b, "- Descarga PDF: %s\n", a.PDF)
	}
	return b.String()
}
