package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alvarosdev/lex-chile-mcp/internal/cgr"
)

// GetCgrCuentaArgs carries the arguments of the get_cgr_cuenta tool.
type GetCgrCuentaArgs struct {
	CuentaID string `json:"cuenta_id" jsonschema:"cuenta id e.g. 2982331"`
	Part     int    `json:"part,omitempty" jsonschema:"document part to read, starting at 1 (default 1); continue with part=2 when part 1 signals more parts"`
}

// GetCgrCuentaOutput is the structured content of get_cgr_cuenta.
type GetCgrCuentaOutput struct {
	CuentaID         string `json:"cuenta_id"`
	NumeroSentencia  string `json:"numero_sentencia"`
	NumeroExpediente string `json:"numero_expediente"`
	Texto            string `json:"texto"`
	FechaSentencia   string `json:"fecha_sentencia"`
	FechaExpediente  string `json:"fecha_expediente"`
	PDFURL           string `json:"pdf_url"`
	PDFURL2          string `json:"pdf_url2"`
	CharCount        int    `json:"char_count"`
	DocumentPart
}

// RegisterGetCgrCuenta registers the get_cgr_cuenta tool.
func RegisterGetCgrCuenta(srv *mcp.Server, client cgr.CgrClient) {
	registerTool(srv, &mcp.Tool{
		Name:        "get_cgr_cuenta",
		Description: "Get a Contraloría cuenta sentencia by its cuenta_id (from search_cgr with source cuentas). Returns numero_sentencia, numero_expediente, sanitized texto, fecha_sentencia, fecha_expediente and PDF URLs with char_count for citation. Long documents arrive in parts: follow the range signal with part=2, part=3…",
	}, makeGetCgrCuenta(client))
}

func makeGetCgrCuenta(client cgr.CgrClient) mcp.ToolHandlerFor[GetCgrCuentaArgs, GetCgrCuentaOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, args GetCgrCuentaArgs) (*mcp.CallToolResult, GetCgrCuentaOutput, error) {
		if strings.TrimSpace(args.CuentaID) == "" {
			return errorResult("cuenta_id is required"), GetCgrCuentaOutput{}, nil
		}
		part, err := checkPart(args.Part)
		if err != nil {
			return errorResult(err.Error()), GetCgrCuentaOutput{}, nil
		}
		full, err := client.GetCuenta(ctx, args.CuentaID)
		if err != nil {
			if errors.Is(err, cgr.ErrCuentaNotFound) {
				return errorResult(fmt.Sprintf("cuenta not found: cuenta_id %q does not exist", args.CuentaID)), GetCgrCuentaOutput{}, nil
			}
			return errorResult(fmt.Sprintf("get cgr cuenta failed: %v", err)), GetCgrCuentaOutput{}, nil
		}
		view, err := viewPart(args.CuentaID, full.Texto, part)
		if err != nil {
			return errorResult(err.Error()), GetCgrCuentaOutput{}, nil
		}
		output := GetCgrCuentaOutput{
			DocumentPart:     view.DocumentPart,
			CuentaID:         full.DocID,
			NumeroSentencia:  full.NumeroSentencia,
			NumeroExpediente: full.NumeroExpediente,
			Texto:            view.text,
			FechaSentencia:   full.FechaSentencia,
			FechaExpediente:  full.FechaExpediente,
			PDFURL:           full.PDF,
			PDFURL2:          full.PDF2,
			CharCount:        full.CharCount,
		}
		text := formatCuenta(full, view)
		if part > 1 {
			text = view.continuation("Cuenta "+full.DocID, "Texto")
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: text},
			},
		}, output, nil
	}
}

func formatCuenta(c cgr.CuentaFull, view documentView) string {
	var b strings.Builder
	// Header with identificadores
	fmt.Fprintf(&b, "# Cuenta %s", c.DocID)
	if c.NumeroSentencia != "" {
		fmt.Fprintf(&b, " — Sentencia %s", c.NumeroSentencia)
	}
	if c.NumeroExpediente != "" {
		fmt.Fprintf(&b, " (Exp. %s)", c.NumeroExpediente)
	}
	b.WriteString("\n\n")
	if c.FechaSentencia != "" {
		fmt.Fprintf(&b, "**Fecha sentencia:** %s\n", c.FechaSentencia)
	}
	if c.FechaExpediente != "" {
		fmt.Fprintf(&b, "**Fecha expediente:** %s\n", c.FechaExpediente)
	}
	if c.FechaDoc != "" {
		fmt.Fprintf(&b, "**Fecha documento:** %s\n", c.FechaDoc)
	}
	fmt.Fprintf(&b, "**Tamaño:** %s chars\n", humanCount(c.CharCount))
	b.WriteString(view.section("Texto", "Texto sin contenido"))
	// Citación con PDFs
	hasPDF := c.PDF != "" || c.PDF2 != ""
	if hasPDF {
		b.WriteString("\n---\n**Citación:**\n")
		if c.PDF != "" {
			fmt.Fprintf(&b, "- PDF: %s\n", c.PDF)
		}
		if c.PDF2 != "" {
			fmt.Fprintf(&b, "- PDF2: %s\n", c.PDF2)
		}
	}
	return b.String()
}
