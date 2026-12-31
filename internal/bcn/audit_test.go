package bcn

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/alvarosdev/lex-chile-mcp/internal/config"
)

const notFoundBody = "El id de la Norma proporcionado (999999999) no se encuentra en nuestra Base de Datos."

func newLawClient(t *testing.T, threshold int, h http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	suite := &LawClientSuite{}
	resources := suite.testResources(server.URL)
	law := resources.Resources[resourceGetLaw]
	law.CircuitBreaker.FailureThreshold = threshold
	resources.Resources[resourceGetLaw] = law
	return NewClient(resources, suite.logger())
}

func TestGetNorma_OutageIsNotReportedAsMissingNorm(t *testing.T) {
	client := newLawClient(t, 100, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	})
	_, err := client.GetNorma(context.Background(), NormaQuery{NormID: 1})
	require.ErrorContains(t, err, "unexpected status 500")
	require.NotErrorIs(t, err, ErrNormaNotFound)
}

func TestGetNorma_WrongIDsAreNotRetriedNorOpenTheBreaker(t *testing.T) {
	var calls atomic.Int32
	client := newLawClient(t, 1, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, notFoundBody, http.StatusInternalServerError)
	})
	for range 3 {
		_, err := client.GetNorma(context.Background(), NormaQuery{NormID: 999999999})
		require.ErrorIs(t, err, ErrNormaNotFound)
	}
	require.Equal(t, int32(3), calls.Load())
}

func TestGetNorma_DateBeforePublicationIsReported(t *testing.T) {
	client := newLawClient(t, 100, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"html":[{"t":"<div><br></div>","i":null}],"metadatos":{"titulo_norma":"X","fecha_publicacion":"2023-09-06"}}`))
	})
	_, err := client.GetNorma(context.Background(), NormaQuery{NormID: 1, VersionDate: "1990-01-01"})
	var missing *NoVersionError
	require.ErrorAs(t, err, &missing)
	require.ErrorContains(t, err, "2023-09-06")
}

func TestSummary_CarriesValidity(t *testing.T) {
	suite := &LawClientSuite{}
	suite.SetT(t)
	body := suite.fixture("norma_2010.json")
	client := newLawClient(t, 100, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	summary, err := client.GetNormaSummary(context.Background(), NormaQuery{NormID: 141599})
	require.NoError(t, err)
	require.False(t, summary.Derogado)
	require.Equal(t, "1999-08-28", summary.FechaPublicacion)
	require.Equal(t, Vigencia{InicioVigencia: "2002-06-13", FinVigencia: "2010-10-24"}, summary.Vigencia)
}

func TestSearchNorma_IgnoresAccentsAndLineBreaks(t *testing.T) {
	norma := NormaFull{
		Html: []HtmlBlock{
			{I: 1, Markdown: "El  plazo\nmáximo será de\n\ntreinta días. Año uno."},
			{I: 19, Markdown: "texto"},
		},
		Estructura: []EstructuraPart{{N: "Encabezado", I: 1}, {N: "Artículo 19º", I: 19, T: 6}},
	}
	for query, id := range map[string]int64{
		"articulo 19": 19, "ARTÍCULO 19°": 19,
		"plazo maximo": 1, "sera de treinta dias": 1, "año": 1,
	} {
		res := searchNorma(norma, query)
		require.Len(t, res.Matches, 1, query)
		require.Equal(t, id, res.Matches[0].SectionID, query)
	}
	require.Empty(t, searchNorma(norma, "ano").Matches, "ñ is a different letter")
	snippet := searchNorma(norma, "maximo").Matches[0].Snippet
	require.Contains(t, snippet, "máximo", "the snippet shows the original text")
}

func TestUnfoldRange(t *testing.T) {
	s := "  Él  dijo\n\nadiós ya"
	folded := []rune(fold(s))
	require.Equal(t, "el dijo adios ya", string(folded))
	start := len([]rune("el "))
	from, to := unfoldRange(s, start, start+len([]rune("dijo adios")))
	require.Equal(t, "dijo\n\nadiós", string([]rune(s)[from:to]))
	require.False(t, strings.Contains(string(folded), "\n"))
}

func TestSummary_RevalidatesWhenNotConfirmedRecently(t *testing.T) {
	var calls atomic.Int32
	client := newLawClient(t, 100, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.Header().Set("ETag", `"v2"`)
			_, _ = w.Write([]byte(`{"metadatos":{"titulo_norma":"X","derogado":true}}`))
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte(`{"metadatos":{"titulo_norma":"X"}}`))
	})
	q := NormaQuery{NormID: 1}
	_, err := client.GetNormaSummary(context.Background(), q)
	require.NoError(t, err)
	entry, _ := client.normas.Get(normaCacheKey(q))
	entry.checked = entry.checked.Add(-summaryFreshness)
	client.normas.Put(normaCacheKey(q), entry)

	summary, err := client.GetNormaSummary(context.Background(), q)
	require.NoError(t, err)
	require.True(t, summary.Derogado, "a law derogated meanwhile must show as derogated")
	require.Equal(t, int32(2), calls.Load())
}

func TestGetNorma_AttemptThatHangsIsRetried(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			<-release
		}
		_, _ = w.Write([]byte(`{"metadatos":{"titulo_norma":"X"}}`))
	}))
	defer server.Close()
	defer close(release)
	suite := &LawClientSuite{}
	resources := suite.testResources(server.URL)
	law := resources.Resources[resourceGetLaw]
	law.Timeout = config.Duration(100 * time.Millisecond)
	resources.Resources[resourceGetLaw] = law

	norma, err := NewClient(resources, suite.logger()).GetNorma(context.Background(), NormaQuery{NormID: 1})
	require.NoError(t, err)
	require.Equal(t, "X", norma.Metadatos.TituloNorma)
	require.Equal(t, int32(2), calls.Load())
}
