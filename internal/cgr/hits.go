package cgr

import (
	"encoding/json"
	"fmt"
	"strings"
)

// excerptChars bounds the text of a search row: the getters return the
// document, the search only helps to choose one.
const excerptChars = 500

// cgrFileURL builds the public address of a document. key is the _id of the
// hit, which for some sources is not the identifier that people cite.
func cgrFileURL(source, key, format string) string {
	return fmt.Sprintf("https://www.contraloria.cl/buscadorpdf/%s/%s/%s", source, key, format)
}

// firstNonEmpty returns the first value that has text.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// excerpt cuts s to excerptChars runes and marks the cut.
func excerpt(s string) string {
	runes := []rune(s)
	if len(runes) <= excerptChars {
		return s
	}
	return string(runes[:excerptChars]) + "…"
}

// publicURL drops the addresses of internal hosts.
func publicURL(url string) string {
	if strings.Contains(url, "172.30.") {
		return ""
	}
	return url
}

// projectHit turns one hit into a search row. The type comes from the index
// of the hit: a "todos" search mixes every type.
func projectHit(h cgrHitEnvelope[json.RawMessage], searched string) (DictamenSummary, error) {
	source := strings.TrimPrefix(h.Index, "cgr-")
	if source == "" {
		source = searched
	}
	if searched != "todos" && source != searched {
		return DictamenSummary{}, fmt.Errorf("index %q does not belong to source %q", h.Index, searched)
	}
	row, err := projectSource(source, h)
	if err != nil {
		return DictamenSummary{}, err
	}
	row.Source = source
	row.URL = publicURL(row.URL)
	row.PDFURL = publicURL(row.PDFURL)
	return row, nil
}

func projectSource(source string, h cgrHitEnvelope[json.RawMessage]) (DictamenSummary, error) {
	switch source {
	case "dictamenes", "instructivos":
		var s cgrSource
		if err := json.Unmarshal(h.Source, &s); err != nil {
			return DictamenSummary{}, err
		}
		id := firstNonEmpty(h.ID, s.DocID)
		return DictamenSummary{
			DictamenID:   id,
			NDictamen:    s.NDictamen,
			NumericID:    s.NumericDocID,
			FechaDoc:     s.FechaDocumento,
			Materia:      SanitizeLinea(s.Materia),
			Descriptores: SanitizeLinea(s.Descriptores),
			Criterio:     SanitizeLinea(s.Criterio),
			Origen:       SanitizeLinea(s.Origen),
			Caracter:     s.Carater,
			URL:          cgrFileURL(source, id, "html"),
			PDFURL:       cgrFileURL(source, id, "pdf"),
		}, nil
	case "contable":
		var s cgrContableSource
		if err := json.Unmarshal(h.Source, &s); err != nil {
			return DictamenSummary{}, err
		}
		numero := firstNonEmpty(s.Numero, s.NumeroAlt)
		key := firstNonEmpty(h.ID, s.DocID)
		return DictamenSummary{
			DictamenID:   firstNonEmpty(numero, key),
			NDictamen:    numero,
			NumericID:    s.DocID,
			FechaDoc:     s.FechaDocumento,
			Materia:      SanitizeLinea(s.Parte),
			Descriptores: SanitizeLinea(s.Tipo),
			Criterio:     SanitizeLinea(s.NormativaContable),
			Origen:       SanitizeLinea(firstNonEmpty(s.Origen, s.OrigenAlt)),
			Caracter:     s.Tipo,
			URL:          cgrFileURL(source, key, "html"),
			PDFURL:       cgrFileURL(source, key, "pdf"),
		}, nil
	case "auditoria":
		var s cgrAuditoriaSource
		if err := json.Unmarshal(h.Source, &s); err != nil {
			return DictamenSummary{}, err
		}
		numero := firstNonEmpty(s.Numero, s.NumeroAlt)
		return DictamenSummary{
			DictamenID:   firstNonEmpty(numero, h.ID, s.DocID),
			NDictamen:    numero,
			NumericID:    s.NumericDocID,
			FechaDoc:     firstNonEmpty(s.FechaDocumento, s.FechaDocAlt),
			Materia:      SanitizeLinea(s.Nombre),
			Descriptores: SanitizeLinea(s.Tipo),
			Criterio:     excerpt(SanitizeTexto(s.Objetivo)),
			Origen:       SanitizeLinea(s.UnidadCgr),
			Caracter:     s.Tipo,
			URL:          s.PDF,
			PDFURL:       s.PDF,
		}, nil
	case "consolidados":
		var s cgrConsolidadoSource
		if err := json.Unmarshal(h.Source, &s); err != nil {
			return DictamenSummary{}, err
		}
		return DictamenSummary{
			DictamenID:   firstNonEmpty(s.Numero, h.ID),
			NDictamen:    s.Numero,
			NumericID:    s.Numero,
			FechaDoc:     s.FechaDocumento,
			Materia:      SanitizeLinea(s.Nombre),
			Descriptores: excerpt(SanitizeTexto(s.Resena)),
			Criterio:     firstNonEmpty(s.Tipo, s.TipoAlt),
			Origen:       SanitizeLinea(s.UnidadCgr),
			Caracter:     s.Tipo,
			URL:          s.PDFWeb,
			PDFURL:       s.PDFWeb,
		}, nil
	case "cuentas":
		var s cgrCuentaSource
		if err := json.Unmarshal(h.Source, &s); err != nil {
			return DictamenSummary{}, err
		}
		return DictamenSummary{
			DictamenID:   firstNonEmpty(h.ID, s.DocID),
			NDictamen:    s.NumeroSentencia,
			NumericID:    s.NumericDocID,
			FechaDoc:     firstNonEmpty(s.FechaSentencia, s.FechaDocumento),
			Materia:      excerpt(SanitizeTexto(s.Texto)),
			Descriptores: SanitizeLinea(s.NumeroExpediente),
			Caracter:     "cuentas",
			URL:          s.PDF,
			PDFURL:       s.PDF,
		}, nil
	case "legislacion":
		var s cgrLegislacionSource
		if err := json.Unmarshal(h.Source, &s); err != nil {
			return DictamenSummary{}, err
		}
		id := firstNonEmpty(h.ID, s.DocID)
		return DictamenSummary{
			DictamenID:   id,
			NDictamen:    firstNonEmpty(s.Numero, s.NumeroAlt),
			NumericID:    s.NumericDocID,
			FechaDoc:     s.FechaDocumento,
			Materia:      SanitizeLinea(s.Materias),
			Descriptores: SanitizeLinea(s.Tipo),
			Criterio:     SanitizeLinea(s.Caracter),
			Origen:       SanitizeLinea(s.Organismo),
			Caracter:     s.Caracter,
			URL:          cgrFileURL(source, id, "html"),
			PDFURL:       cgrFileURL(source, id, "pdf"),
		}, nil
	case "web":
		var s cgrWebSource
		if err := json.Unmarshal(h.Source, &s); err != nil {
			return DictamenSummary{}, err
		}
		// fecha_documento is the crawl time of the page, not a document
		// date, so web rows carry no date.
		return DictamenSummary{
			Materia:      firstNonEmpty(SanitizeLinea(s.Title), excerpt(SanitizeTexto(s.Texto))),
			Descriptores: SanitizeLinea(s.Categoria),
			URL:          webURL(h.ID),
		}, nil
	}
	return DictamenSummary{}, fmt.Errorf("unknown index %q", h.Index)
}

// webURL accepts only addresses: the _id of a web hit is the page URL.
func webURL(id string) string {
	if strings.HasPrefix(id, "https://") || strings.HasPrefix(id, "http://") {
		return id
	}
	return ""
}
