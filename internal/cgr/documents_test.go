package cgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/alvarosdev/lex-chile-mcp/internal/config"
	"github.com/alvarosdev/lex-chile-mcp/internal/upstream"
)

// The hits below keep the shape of real responses (2026-12-30): the _id of
// auditorias and contables is a hash, and doc_id may be missing.
const (
	auditoria668    = `{"_index":"cgr-auditoria","_id":"8926f3c060fd847e98e42160c2f0bc48","_source":{"número":"668/2026","nombre":"INFORME FINAL N° 668","contenido_pdf":"menciona el informe 371/2026","numeric_doc_id":"668","pdf":"https://www.contraloria.cl/668"}}`
	auditoria371    = `{"_index":"cgr-auditoria","_id":"f1a960c54f552aeb13c7f3c0b230610e","_source":{"número":"371/2026","nombre":"JUZGADO DE GARANTÍA DE QUILLOTA","universo":"100 cuentas","muestra":"20 cuentas","servicio_":"JUZGADO DE GARANTIA","numeric_doc_id":"371","pdf":"https://www.contraloria.cl/371"}}`
	auditoria371Old = `{"_index":"cgr-auditoria","_id":"aaaa","_source":{"número":"371/2019","nombre":"OTRO INFORME","pdf":"https://www.contraloria.cl/371-2019"}}`
	contable        = `{"_index":"cgr-contable","_id":"8AED4CFE52F3954584258E0C006C94E4","_source":{"doc_id":"8AED4CFE52F3954584258E0C006C94E4","número":"E080961","normativa_contable":"OFE0809612600","tipo":"Oficio","parte":"La Pintana","texto":"texto","fecha_documento":"2026-04-27T00:00:00+00:00"}}`
	consolidado     = `{"_index":"cgr-consolidados","_id":"36","_source":{"numero":"CIC21/2026","nombre":"Consolidado 21","sector":"CGR","contenido_extraido":"c","documento_cic_pdf_web":"https://www.contraloria.cl/cic"}}`
	legislacion     = `{"_index":"cgr-legislacion","_id":"RZA005691400","_source":{"doc_id":"RZA005691400","tipo":"RESOLUCION","número":"569","fecha_promulgación":"2014-11-21","fecha_publicación":"2014-11-27","dl_asociada":"Ley 10336","texto_":"t"}}`
	cuenta          = `{"_index":"cgr-cuentas","_id":"2982331","_source":{"doc_id":"2982331","numero_sentencia":"82331","fecha_expediente":"22-02-2019","fecha_documento":"2023-08-09","texto":"%s"}}`
	instructivo     = `{"_index":"cgr-instructivos","_id":"IN23N26","_source":{"doc_id":"IN23N26","n_dictamen":"23","materia":"m"}}`
	webPage         = `{"_index":"cgr-web","_id":"https://www.contraloria.cl/web/cgr/convenios-biobio","_source":{"title":"Convenios Biobío","texto":"t","categoria":"Convenios","url":"https://172.30.20.209/web/cgr/convenios-biobio","fecha_documento":"2026-12-31T02:05:47.304Z"}}`
)

func envelope(total int, hits ...string) string {
	return fmt.Sprintf(`{"hits":{"total":{"value":%d,"relation":"eq"},"hits":[%s]}}`, total, strings.Join(hits, ","))
}

// serveHits builds a client whose API answers with the given function.
func serveHits(t *testing.T, answer func(req cgrSearchRequest) string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req cgrSearchRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_, _ = io.WriteString(w, answer(req))
	}))
	t.Cleanup(server.Close)
	return NewClient((&CgrClientSuite{}).testResources(server.URL), slog.New(slog.DiscardHandler))
}

func TestGetAuditoria_SkipsDocumentThatOnlyMentionsTheID(t *testing.T) {
	for _, id := range []string{"371/2026", "371N26", "371n26", "371"} {
		client := serveHits(t, func(req cgrSearchRequest) string {
			if req.Search == "371N26" {
				return envelope(0) // the API does not index this form
			}
			return envelope(2, auditoria668, auditoria371)
		})
		full, err := client.GetAuditoria(context.Background(), id)
		require.NoError(t, err, id)
		require.Equal(t, "371/2026", full.Numero, id)
		require.Equal(t, "371/2026", full.DocID, "the id must work in the getter, not be a hash")
		require.Equal(t, "100 cuentas", full.Universo)
		require.Equal(t, "20 cuentas", full.Muestra)
		require.Equal(t, "JUZGADO DE GARANTIA", full.Servicio)
	}
}

func TestGetAuditoria_NeverReturnsAnotherDocument(t *testing.T) {
	client := serveHits(t, func(cgrSearchRequest) string { return envelope(1, auditoria668) })
	_, err := client.GetAuditoria(context.Background(), "371/2026")
	require.ErrorIs(t, err, ErrAuditoriaNotFound)
}

func TestGetAuditoria_AmbiguousIDListsCandidates(t *testing.T) {
	client := serveHits(t, func(cgrSearchRequest) string { return envelope(2, auditoria371, auditoria371Old) })
	_, err := client.GetAuditoria(context.Background(), "371")
	var ambiguous *AmbiguousIDError
	require.True(t, errors.As(err, &ambiguous), "got %v", err)
	require.ErrorContains(t, err, "371/2026")
	require.ErrorContains(t, err, "371/2019")
}

func TestGetAuditoria_SameNumberTwice(t *testing.T) {
	twin := strings.NewReplacer("aaaa", "bbbb", "OTRO INFORME", "INFORME GEMELO").Replace(auditoria371Old)
	client := serveHits(t, func(req cgrSearchRequest) string {
		require.Equal(t, "371/2019", req.Search)
		return envelope(2, auditoria371Old, twin)
	})
	_, err := client.GetAuditoria(context.Background(), "371/2019")
	require.ErrorContains(t, err, "371/2019@bbbb")
	full, err := client.GetAuditoria(context.Background(), "371/2019@bbbb")
	require.NoError(t, err)
	require.Equal(t, "INFORME GEMELO", full.Nombre)
}

func TestGetLegislacion_AcceptsTheIDsThatSearchReturns(t *testing.T) {
	for _, id := range []string{"LEN152676316", "DFN002496000", "LEN1862087LO"} {
		client := serveHits(t, func(cgrSearchRequest) string {
			return envelope(1, strings.ReplaceAll(legislacion, "RZA005691400", id))
		})
		full, err := client.GetLegislacion(context.Background(), id)
		require.NoError(t, err)
		require.Equal(t, id, full.DocID)
	}
}

func TestGetDocument_AsksByRelevanceWhenNotInTheNewestHits(t *testing.T) {
	var orders []string
	client := serveHits(t, func(req cgrSearchRequest) string {
		orders = append(orders, req.Order)
		if req.Order == "score" {
			return envelope(50, auditoria371)
		}
		return envelope(50, auditoria668)
	})
	full, err := client.GetAuditoria(context.Background(), "371/2026")
	require.NoError(t, err)
	require.Equal(t, "371/2026", full.Numero)
	require.Equal(t, []string{"date", "score"}, orders)
}

func TestGetDocument_UnreadableHitIsNotReportedAsMissing(t *testing.T) {
	client := serveHits(t, func(cgrSearchRequest) string {
		return envelope(1, `{"_index":"cgr-auditoria","_id":"x","_source":{"número":371}}`)
	})
	_, err := client.GetAuditoria(context.Background(), "371/2026")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrAuditoriaNotFound)
}

func TestGetContable_AcceptsEveryPublicID(t *testing.T) {
	for _, id := range []string{"E080961", "OFE0809612600", "E080961N26"} {
		client := serveHits(t, func(req cgrSearchRequest) string {
			if req.Search == "E080961N26" {
				return envelope(0)
			}
			return envelope(1, contable)
		})
		full, err := client.GetContable(context.Background(), id)
		require.NoError(t, err, id)
		require.Equal(t, "E080961", full.DocID)
		require.Equal(t, "https://www.contraloria.cl/buscadorpdf/contable/8AED4CFE52F3954584258E0C006C94E4/pdf", full.PDFURL)
	}
}

func TestGetters_FillEveryUpstreamField(t *testing.T) {
	ctx := context.Background()
	client := serveHits(t, func(req cgrSearchRequest) string {
		return envelope(1, map[string]string{
			"consolidados": consolidado, "legislacion": legislacion,
			"cuentas": fmt.Sprintf(cuenta, "t"), "instructivos": instructivo,
		}[req.Source])
	})
	cic, err := client.GetConsolidado(ctx, "CIC21/2026")
	require.NoError(t, err)
	require.Equal(t, "CGR", cic.Sector)

	leg, err := client.GetLegislacion(ctx, "RZA005691400")
	require.NoError(t, err)
	require.Equal(t, "2014-11-21", leg.FechaPromulgacion)
	require.Equal(t, "2014-11-27", leg.FechaPublicacion)
	require.Equal(t, "Ley 10336", leg.DLAsociada)
	require.Equal(t, "https://www.contraloria.cl/buscadorpdf/legislacion/RZA005691400/pdf", leg.PDFURL)

	cta, err := client.GetCuenta(ctx, "2982331")
	require.NoError(t, err)
	require.Equal(t, "22-02-2019", cta.FechaExpediente)

	ins, err := client.GetInstructivo(ctx, "IN23N26")
	require.NoError(t, err)
	require.Equal(t, "https://www.contraloria.cl/buscadorpdf/instructivos/IN23N26/pdf", ins.PDFURL)
}

func TestSearchTodos_DescribesEachHitByItsType(t *testing.T) {
	client := serveHits(t, func(cgrSearchRequest) string {
		return envelope(8, webPage, auditoria371, contable, consolidado, instructivo, legislacion,
			fmt.Sprintf(cuenta, strings.Repeat("a", 5000)), `{"_index":"cgr-web","_id":"x","_source":[]}`)
	})
	res, err := client.Search(context.Background(), SearchParams{Query: "q", Source: "todos"})
	require.NoError(t, err)
	require.Equal(t, 1, res.Skipped, "unreadable hits are counted, never hidden")
	require.Len(t, res.Results, 7)
	want := []struct{ source, id, url string }{
		{"web", "", "https://www.contraloria.cl/web/cgr/convenios-biobio"},
		{"auditoria", "371/2026", "https://www.contraloria.cl/371"},
		{"contable", "E080961", "https://www.contraloria.cl/buscadorpdf/contable/8AED4CFE52F3954584258E0C006C94E4/html"},
		{"consolidados", "CIC21/2026", "https://www.contraloria.cl/cic"},
		{"instructivos", "IN23N26", "https://www.contraloria.cl/buscadorpdf/instructivos/IN23N26/html"},
		{"legislacion", "RZA005691400", "https://www.contraloria.cl/buscadorpdf/legislacion/RZA005691400/html"},
		{"cuentas", "2982331", ""},
	}
	for i, w := range want {
		got := res.Results[i]
		require.Equal(t, w.source, got.Source)
		require.Equal(t, w.id, got.DictamenID, w.source)
		require.Equal(t, w.url, got.URL, w.source)
	}
	require.Equal(t, "Convenios Biobío", res.Results[0].Materia)
	require.Empty(t, res.Results[0].FechaDoc, "the crawl time is not a document date")
	require.Less(t, len(res.Results[6].Materia), 600, "a row is not the whole judgment")
}

func TestEmbeddedContract_PacesContraloria(t *testing.T) {
	resources, err := config.LoadEmbedded()
	require.NoError(t, err)
	client := NewClient(resources, slog.New(slog.DiscardHandler))
	search, count := client.clients[resourceCgrSearch].RateLimiter(), client.clients[resourceCgrCount].RateLimiter()
	require.NotNil(t, search)
	require.Same(t, search, count, "both resources are the same service")
}

func TestPolicy_LeavesTimeToRetryAnAttemptThatHangs(t *testing.T) {
	for _, source := range allowedSources {
		attempt, retry := policyForSource(source)
		require.Less(t, 2*attempt+time.Duration(retry.MaxBackoff), operationLimit, source)
	}
}

func TestClient_SpacesSearchesAndCountsTogether(t *testing.T) {
	const interval = 100 * time.Millisecond
	var mu sync.Mutex
	var times []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		_, _ = io.WriteString(w, envelope(1, auditoria371))
	}))
	defer server.Close()
	resources := (&CgrClientSuite{}).testResources(server.URL)
	for name, res := range resources.Resources {
		res.MinInterval = config.Duration(interval)
		resources.Resources[name] = res
	}
	client := NewClient(resources, slog.New(slog.DiscardHandler))

	var wg sync.WaitGroup
	wg.Go(func() { _, _ = client.CountJurisprudencia(context.Background(), "q", false) })
	wg.Go(func() { _, _ = client.Search(context.Background(), SearchParams{Query: "q", Source: "auditoria"}) })
	wg.Go(func() { _, _ = client.GetAuditoria(context.Background(), "371/2026") })
	wg.Wait()
	require.Len(t, times, 3)
	require.GreaterOrEqual(t, times[2].Sub(times[0]), 2*interval-20*time.Millisecond)
}

func TestClient_CancelingOneCallerDoesNotFailTheOther(t *testing.T) {
	arrived, release := make(chan struct{}, 1), make(chan struct{})
	client := serveHits(t, func(cgrSearchRequest) string {
		arrived <- struct{}{}
		<-release
		return envelope(1, auditoria371)
	})
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := client.GetAuditoria(ctx, "371/2026")
		first <- err
	}()
	<-arrived
	second := make(chan error, 1)
	go func() {
		_, err := client.GetAuditoria(context.Background(), "371/2026")
		second <- err
	}()
	time.Sleep(20 * time.Millisecond) // let the second caller join
	cancel()
	require.ErrorIs(t, <-first, context.Canceled)
	close(release)
	require.NoError(t, <-second)
}

func TestPost_AttemptThatHangsIsRetried(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	client := serveHits(t, func(cgrSearchRequest) string {
		if calls.Add(1) == 1 {
			<-release
		}
		return envelope(0)
	})
	t.Cleanup(func() { close(release) }) // runs before the server closes
	ctx, cancel := upstream.WithLimit(context.Background(), 5*time.Second)
	defer cancel()
	retry := config.Retry{Attempts: 1, Backoff: config.Duration(time.Millisecond), MaxBackoff: config.Duration(time.Millisecond)}
	start := time.Now()
	_, err := client.post(ctx, resourceCgrSearch, "/x", cgrSearchRequest{}, 100*time.Millisecond, retry, 1000)
	require.NoError(t, err)
	require.Equal(t, int32(2), calls.Load())
	require.Less(t, time.Since(start), 3*time.Second)
}

func TestPost_FullQueueAsksToRetryLater(t *testing.T) {
	client := serveHits(t, func(cgrSearchRequest) string { return envelope(0) })
	client.clients[resourceCgrSearch].SetRateLimiter(upstream.NewPacer(time.Hour))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := client.Search(ctx, SearchParams{Query: "a"})
	require.NoError(t, err)
	_, err = client.post(ctx, resourceCgrSearch, "/x", cgrSearchRequest{}, time.Second, config.Retry{}, 1000)
	require.ErrorIs(t, err, errBusy)
}
