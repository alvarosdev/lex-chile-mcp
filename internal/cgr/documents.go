package cgr

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/alvarosdev/lex-chile-mcp/internal/upstream"
)

// AmbiguousIDError means that several documents share the requested
// identifier. Choosing one silently would cite the wrong document.
type AmbiguousIDError struct {
	ID         string
	Candidates []string
}

func (e *AmbiguousIDError) Error() string {
	return fmt.Sprintf("%q matches %d documents, use a more specific id: %s",
		e.ID, len(e.Candidates), strings.Join(e.Candidates, "; "))
}

// idRule validates the identifier of one source before any request.
type idRule struct {
	name   string
	maxLen int
	re     *regexp.Regexp
}

func (r idRule) parse(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%s is required", r.name)
	}
	if strings.ContainsAny(raw, "\n\r") {
		return "", fmt.Errorf("invalid %s %q", r.name, raw)
	}
	id := strings.ToUpper(strings.TrimSpace(raw))
	if len(id) > r.maxLen {
		return "", fmt.Errorf("invalid %s %q: too long", r.name, id)
	}
	if !r.re.MatchString(id) {
		return "", fmt.Errorf("invalid %s %q", r.name, id)
	}
	return id, nil
}

// document describes how to fetch one type of document. The API has no
// endpoint by id: a getter is an exact text search, which also returns the
// documents that only mention the id. Only a hit that carries the id counts.
type document[S, F any] struct {
	source   string
	rule     idRule
	notFound error
	maxBytes int64
	// term rewrites the id to the form that the API indexes. Optional.
	term func(id string) string
	// unique returns the keys that identify one document.
	unique func(h cgrHitEnvelope[S]) []string
	// shared returns the keys that several documents may have. Optional.
	shared func(h cgrHitEnvelope[S]) []string
	// label describes a hit when the id is ambiguous. Optional.
	label func(h cgrHitEnvelope[S]) string
	build func(h cgrHitEnvelope[S]) F
}

// getDocument validates the id, then serves it from the cache or the API.
func getDocument[S, F any](ctx context.Context, c *Client, d document[S, F], cache *upstream.Cache[F], rawID string) (F, error) {
	var zero F
	id, err := d.rule.parse(rawID)
	if err != nil {
		return zero, err
	}
	if v, ok := cache.Get(id); ok {
		return v, nil
	}
	return upstream.Share(ctx, &c.flights, "get:"+d.source+":"+id, operationLimit, func(ctx context.Context) (F, error) {
		full, err := fetchDocument(ctx, c, d, id)
		if err == nil {
			cache.Put(id, full)
		}
		return full, err
	})
}

func fetchDocument[S, F any](ctx context.Context, c *Client, d document[S, F], id string) (F, error) {
	var zero F
	term := id
	if d.term != nil {
		term = d.term(id)
	}
	// The newest hits may not include the document when many others mention
	// it. In that case, ask once more by relevance.
	for _, order := range []string{"date", "score"} {
		data, err := c.searchRequest(ctx, SearchParams{
			Query: term, ExactSearch: true, Order: order, Page: 1, Source: d.source,
		}, d.maxBytes)
		if err != nil {
			c.logger.Error("cgr get failed", "source", d.source, "id", id, "error", err)
			return zero, fmt.Errorf("get %s: %w", d.source, err)
		}
		var envelope cgrSearchEnvelope[json.RawMessage]
		if err := json.Unmarshal(data, &envelope); err != nil {
			return zero, fmt.Errorf("get %s: decode failed: %w", d.source, err)
		}
		h, err := selectHit(d, envelope.Hits.Hits, id)
		if err != nil {
			return zero, err
		}
		if h != nil {
			return d.build(*h), nil
		}
		if envelope.Hits.Total.Value <= len(envelope.Hits.Hits) {
			break
		}
	}
	return zero, d.notFound
}

// selectHit returns the hit that carries the id, or nil when there is none.
func selectHit[S, F any](d document[S, F], raw []cgrHitEnvelope[json.RawMessage], id string) (*cgrHitEnvelope[S], error) {
	var shared []cgrHitEnvelope[S]
	var decodeErr error
	for _, r := range raw {
		if r.Index != "" && r.Index != "cgr-"+d.source {
			continue
		}
		h := cgrHitEnvelope[S]{ID: r.ID, Index: r.Index, Score: r.Score}
		if err := json.Unmarshal(r.Source, &h.Source); err != nil {
			decodeErr = err
			continue
		}
		if hasKey(d.unique(h), id) {
			return &h, nil
		}
		if d.shared != nil && hasKey(d.shared(h), id) {
			shared = append(shared, h)
		}
	}
	switch {
	case len(shared) == 1:
		return &shared[0], nil
	case len(shared) > 1:
		ambiguous := &AmbiguousIDError{ID: id}
		for _, h := range shared {
			ambiguous.Candidates = append(ambiguous.Candidates, d.label(h))
		}
		return nil, ambiguous
	case decodeErr != nil:
		// The unreadable hit may be the document: do not say "not found".
		return nil, fmt.Errorf("get %s: decode failed: %w", d.source, decodeErr)
	}
	return nil, nil
}

func hasKey(keys []string, id string) bool {
	for _, k := range keys {
		if k != "" && strings.EqualFold(strings.TrimSpace(k), id) {
			return true
		}
	}
	return false
}

// shortYearRe splits ids such as 371N26: a number and a two-digit year.
var shortYearRe = regexp.MustCompile(`^([A-Z]*[0-9]+)N([0-9]{2})$`)

// shortYearID builds the 371N26 form from the number and the document date.
func shortYearID(numero, fecha string) string {
	if numero == "" || len(fecha) < 4 {
		return ""
	}
	return numero + "N" + fecha[2:4]
}

// GetDictamen returns the full dictamen.
func (c *Client) GetDictamen(ctx context.Context, dictamenID string) (DictamenFull, error) {
	return getDocument(ctx, c, dictamenDocument, c.dictamenes, dictamenID)
}

var dictamenDocument = document[cgrSource, DictamenFull]{
	source:   "dictamenes",
	rule:     idRule{name: "dictamen_id", maxLen: 40, re: regexp.MustCompile(`^[A-Z]*[0-9]+N[0-9]{2}$`)},
	notFound: ErrDictamenNotFound,
	maxBytes: maxSearchBytes,
	unique:   func(h cgrHitEnvelope[cgrSource]) []string { return []string{h.ID, h.Source.DocID} },
	build: func(h cgrHitEnvelope[cgrSource]) DictamenFull {
		s := h.Source
		id := firstNonEmpty(h.ID, s.DocID)
		doc := SanitizeTexto(s.Documento)
		return DictamenFull{
			DictamenSummary: DictamenSummary{
				DictamenID:   id,
				NDictamen:    s.NDictamen,
				NumericID:    s.NumericDocID,
				FechaDoc:     s.FechaDocumento,
				Materia:      SanitizeLinea(s.Materia),
				Descriptores: SanitizeLinea(s.Descriptores),
				Criterio:     SanitizeLinea(s.Criterio),
				Origen:       SanitizeLinea(s.Origen),
				Caracter:     s.Carater,
				URL:          cgrFileURL("dictamenes", id, "html"),
				PDFURL:       cgrFileURL("dictamenes", id, "pdf"),
			},
			Destinatarios:  SanitizeLinea(s.Destinatarios),
			Abogados:       SanitizeLinea(s.Abogados),
			FuentesLegales: SanitizeLinea(s.FuentesLegales),
			Documento:      doc,
			CharCount:      len([]rune(doc)),
		}
	},
}

// GetInstructivo returns the full instructivo.
func (c *Client) GetInstructivo(ctx context.Context, instructivoID string) (InstructivoFull, error) {
	return getDocument(ctx, c, instructivoDocument, c.instructivos, instructivoID)
}

var instructivoDocument = document[cgrSource, InstructivoFull]{
	source:   "instructivos",
	rule:     idRule{name: "instructivo_id", maxLen: 40, re: regexp.MustCompile(`^[A-Z]{0,3}[0-9]{1,6}N[0-9]{2}$`)},
	notFound: ErrInstructivoNotFound,
	maxBytes: maxSearchBytes,
	unique:   func(h cgrHitEnvelope[cgrSource]) []string { return []string{h.ID, h.Source.DocID} },
	build: func(h cgrHitEnvelope[cgrSource]) InstructivoFull {
		s := h.Source
		id := firstNonEmpty(h.ID, s.DocID)
		doc := SanitizeTexto(s.Documento)
		return InstructivoFull{
			InstructivoSummary: InstructivoSummary{
				InstructivoID: id,
				NDictamen:     s.NDictamen,
				NumericID:     s.NumericDocID,
				FechaDoc:      s.FechaDocumento,
				Materia:       SanitizeLinea(s.Materia),
				Descriptores:  SanitizeLinea(s.Descriptores),
				Caracter:      s.Carater,
				URL:           cgrFileURL("instructivos", id, "html"),
				PDFURL:        cgrFileURL("instructivos", id, "pdf"),
			},
			Destinatarios:  SanitizeTexto(s.Destinatarios),
			Abogados:       SanitizeLinea(s.Abogados),
			FuentesLegales: SanitizeLinea(s.FuentesLegales),
			Documento:      doc,
			CharCount:      len([]rune(doc)),
		}
	},
}

// GetContable returns the full contable oficio.
func (c *Client) GetContable(ctx context.Context, contableID string) (ContableFull, error) {
	return getDocument(ctx, c, contableDocument, c.contables, contableID)
}

var contableDocument = document[cgrContableSource, ContableFull]{
	source:   "contable",
	rule:     idRule{name: "contable_id", maxLen: 40, re: regexp.MustCompile(`^(E[0-9]{1,6}|OFE[0-9]{10,13}|[A-Z]*[0-9]+N[0-9]{2})$`)},
	notFound: ErrContableNotFound,
	maxBytes: 2 << 20,
	// The API indexes the number alone: E080961N26 finds nothing.
	term: func(id string) string {
		if m := shortYearRe.FindStringSubmatch(id); m != nil {
			return m[1]
		}
		return id
	},
	unique: func(h cgrHitEnvelope[cgrContableSource]) []string {
		return []string{h.ID, h.Source.DocID, h.Source.NormativaContable}
	},
	shared: func(h cgrHitEnvelope[cgrContableSource]) []string {
		numero := firstNonEmpty(h.Source.Numero, h.Source.NumeroAlt)
		return []string{numero, shortYearID(numero, h.Source.FechaDocumento)}
	},
	label: func(h cgrHitEnvelope[cgrContableSource]) string {
		return h.Source.NormativaContable + " (" + h.Source.FechaDocumento + ")"
	},
	build: func(h cgrHitEnvelope[cgrContableSource]) ContableFull {
		s := h.Source
		numero := firstNonEmpty(s.Numero, s.NumeroAlt)
		key := firstNonEmpty(h.ID, s.DocID)
		texto := SanitizeTexto(s.Texto)
		return ContableFull{
			ContableSummary: ContableSummary{
				DocID:             firstNonEmpty(numero, key),
				Numero:            numero,
				NormativaContable: s.NormativaContable,
				Tipo:              SanitizeLinea(s.Tipo),
				Parte:             SanitizeTexto(s.Parte),
				Destinatarios:     SanitizeTexto(s.Destinatarios),
				FechaDoc:          s.FechaDocumento,
				Origen:            SanitizeLinea(firstNonEmpty(s.Origen, s.OrigenAlt)),
				URL:               cgrFileURL("contable", key, "html"),
				PDFURL:            cgrFileURL("contable", key, "pdf"),
			},
			Texto:     texto,
			CharCount: len([]rune(texto)),
		}
	},
}

// GetAuditoria returns the full auditoria informe.
func (c *Client) GetAuditoria(ctx context.Context, auditoriaID string) (AuditoriaFull, error) {
	return getDocument(ctx, c, auditoriaDocument, c.auditorias, auditoriaID)
}

var auditoriaDocument = document[cgrAuditoriaSource, AuditoriaFull]{
	source:   "auditoria",
	rule:     idRule{name: "auditoria_id", maxLen: 40, re: regexp.MustCompile(`^([0-9]{1,6}/[0-9]{4}(@[0-9A-Z]+)?|[A-Z]*[0-9]+N[0-9]{2}|[0-9]{1,6})$`)},
	notFound: ErrAuditoriaNotFound,
	maxBytes: maxSearchBytes,
	// The API indexes 371/2026: 371N26 finds nothing.
	term: func(id string) string {
		if m := shortYearRe.FindStringSubmatch(id); m != nil {
			century := "20"
			if m[2] >= "70" {
				century = "19"
			}
			return m[1] + "/" + century + m[2]
		}
		numero, _, _ := strings.Cut(id, "@")
		return numero
	},
	// Different audits can have the same number and year (371/2019 has two):
	// 371/2019@<_id> selects one of them.
	unique: func(h cgrHitEnvelope[cgrAuditoriaSource]) []string {
		return []string{h.ID, h.Source.DocID, firstNonEmpty(h.Source.Numero, h.Source.NumeroAlt) + "@" + h.ID}
	},
	shared: func(h cgrHitEnvelope[cgrAuditoriaSource]) []string {
		numero := firstNonEmpty(h.Source.Numero, h.Source.NumeroAlt)
		number, year, _ := strings.Cut(numero, "/")
		return []string{numero, number, shortYearID(number, year)}
	},
	label: func(h cgrHitEnvelope[cgrAuditoriaSource]) string {
		return firstNonEmpty(h.Source.Numero, h.Source.NumeroAlt) + "@" + h.ID + " (" + SanitizeLinea(h.Source.Nombre) + ")"
	},
	build: func(h cgrHitEnvelope[cgrAuditoriaSource]) AuditoriaFull {
		s := h.Source
		numero := firstNonEmpty(s.Numero, s.NumeroAlt)
		contenido := SanitizeTexto(s.ContenidoPDF)
		total := len([]rune(contenido))
		if total > 30000 {
			contenido = string([]rune(contenido)[:30000]) + "\n\n[contenido truncado, ver PDF oficial]"
		}
		return AuditoriaFull{
			AuditoriaSummary: AuditoriaSummary{
				DocID:     firstNonEmpty(numero, h.ID, s.DocID),
				Numero:    numero,
				Nombre:    SanitizeLinea(s.Nombre),
				Tipo:      SanitizeLinea(s.Tipo),
				Objetivo:  SanitizeTexto(s.Objetivo),
				UnidadCgr: SanitizeLinea(s.UnidadCgr),
				FechaDoc:  firstNonEmpty(s.FechaDocumento, s.FechaDocAlt),
				PDF:       publicURL(s.PDF),
			},
			Conclusiones:  SanitizeTexto(s.Conclusiones),
			Universo:      SanitizeTexto(s.Universo),
			Muestra:       SanitizeTexto(s.Muestra),
			Servicio:      SanitizeLinea(s.Servicio),
			Destinatarios: SanitizeTexto(s.Destinatarios),
			ContenidoPDF:  contenido,
			CharCount:     total,
		}
	},
}

// GetConsolidado returns the full consolidado.
func (c *Client) GetConsolidado(ctx context.Context, consolidadoID string) (ConsolidadoFull, error) {
	return getDocument(ctx, c, consolidadoDocument, c.consolidados, consolidadoID)
}

var consolidadoDocument = document[cgrConsolidadoSource, ConsolidadoFull]{
	source:   "consolidados",
	rule:     idRule{name: "consolidado_id", maxLen: 20, re: regexp.MustCompile(`^CIC[0-9]{1,4}/[0-9]{4}$`)},
	notFound: ErrConsolidadoNotFound,
	maxBytes: 2 << 20,
	unique: func(h cgrHitEnvelope[cgrConsolidadoSource]) []string {
		return []string{h.ID, h.Source.Numero}
	},
	build: func(h cgrHitEnvelope[cgrConsolidadoSource]) ConsolidadoFull {
		s := h.Source
		contenido := SanitizeTexto(s.ContenidoExtraido)
		return ConsolidadoFull{
			ConsolidadoSummary: ConsolidadoSummary{
				Numero:    s.Numero,
				Nombre:    SanitizeLinea(s.Nombre),
				Resena:    SanitizeTexto(s.Resena),
				Tipo:      SanitizeLinea(firstNonEmpty(s.Tipo, s.TipoAlt)),
				FechaDoc:  s.FechaDocumento,
				UnidadCgr: SanitizeLinea(s.UnidadCgr),
				Sector:    SanitizeLinea(s.Sector),
				PDFWeb:    publicURL(s.PDFWeb),
			},
			ContenidoExtraido: contenido,
			CharCount:         len([]rune(contenido)),
		}
	},
}

// GetCuenta returns the full cuenta sentencia.
func (c *Client) GetCuenta(ctx context.Context, cuentaID string) (CuentaFull, error) {
	return getDocument(ctx, c, cuentaDocument, c.cuentas, cuentaID)
}

var cuentaDocument = document[cgrCuentaSource, CuentaFull]{
	source:   "cuentas",
	rule:     idRule{name: "cuenta_id", maxLen: 20, re: regexp.MustCompile(`^[0-9]{1,12}$`)},
	notFound: ErrCuentaNotFound,
	maxBytes: 2 << 20,
	unique:   func(h cgrHitEnvelope[cgrCuentaSource]) []string { return []string{h.ID, h.Source.DocID} },
	shared:   func(h cgrHitEnvelope[cgrCuentaSource]) []string { return []string{h.Source.NumeroSentencia} },
	label: func(h cgrHitEnvelope[cgrCuentaSource]) string {
		return firstNonEmpty(h.ID, h.Source.DocID) + " (" + h.Source.FechaSentencia + ")"
	},
	build: func(h cgrHitEnvelope[cgrCuentaSource]) CuentaFull {
		s := h.Source
		texto := SanitizeTexto(s.Texto)
		return CuentaFull{
			CuentaSummary: CuentaSummary{
				DocID:            firstNonEmpty(h.ID, s.DocID),
				NumeroSentencia:  SanitizeLinea(s.NumeroSentencia),
				NumeroExpediente: SanitizeLinea(s.NumeroExpediente),
				Texto:            texto,
				FechaSentencia:   s.FechaSentencia,
				FechaExpediente:  s.FechaExpediente,
				FechaDoc:         s.FechaDocumento,
				PDF:              publicURL(s.PDF),
				PDF2:             publicURL(s.PDF2),
			},
			CharCount: len([]rune(texto)),
		}
	},
}

// GetLegislacion returns the full legislacion entry.
func (c *Client) GetLegislacion(ctx context.Context, legislacionID string) (LegislacionFull, error) {
	return getDocument(ctx, c, legislacionDocument, c.legislaciones, legislacionID)
}

var legislacionDocument = document[cgrLegislacionSource, LegislacionFull]{
	source:   "legislacion",
	rule:     idRule{name: "legislacion_id", maxLen: 40, re: regexp.MustCompile(`^[A-Z]{3}[0-9A-Z]{6,15}$`)},
	notFound: ErrLegislacionNotFound,
	maxBytes: maxSearchBytes,
	unique:   func(h cgrHitEnvelope[cgrLegislacionSource]) []string { return []string{h.ID, h.Source.DocID} },
	build: func(h cgrHitEnvelope[cgrLegislacionSource]) LegislacionFull {
		s := h.Source
		id := firstNonEmpty(h.ID, s.DocID)
		texto := SanitizeTexto(s.Texto)
		return LegislacionFull{
			LegislacionSummary: LegislacionSummary{
				DocID:             id,
				Tipo:              SanitizeLinea(s.Tipo),
				Numero:            firstNonEmpty(s.Numero, s.NumeroAlt),
				Organismo:         SanitizeLinea(s.Organismo),
				Materias:          SanitizeTexto(s.Materias),
				Caracter:          SanitizeLinea(s.Caracter),
				FechaDoc:          s.FechaDocumento,
				FechaPromulgacion: s.FechaPromulg,
				FechaPublicacion:  s.FechaPublic,
				DLAsociada:        SanitizeLinea(s.DLAsociada),
				URL:               cgrFileURL("legislacion", id, "html"),
				PDFURL:            cgrFileURL("legislacion", id, "pdf"),
			},
			Texto:     texto,
			CharCount: len([]rune(texto)),
		}
	},
}
