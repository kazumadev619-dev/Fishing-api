//go:build lintfixture

package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/kazumadev619-dev/fishing-api/internal/interface/openapi"
)

// わざと違反したコード。scripts/check-lint-fixture.sh が、行末に want と書いた行がすべて指摘されることを確かめる。
func lintFixtureViolations(c *gin.Context, w http.ResponseWriter) {
	c.JSON(http.StatusBadRequest, gin.H{})                // want
	c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{}) // want
	c.AbortWithStatus(http.StatusBadRequest)              // want
	c.String(http.StatusBadRequest, "x")                  // want
	c.Status(http.StatusBadRequest)                       // want
	http.Error(w, "x", http.StatusBadRequest)             // want
	http.NotFound(w, nil)                                 // want
	c.Negotiate(http.StatusBadRequest, gin.Negotiate{})   // want
	w.WriteHeader(http.StatusBadRequest)                  // want
	c.Writer.WriteHeader(http.StatusBadRequest)           // want
	_ = openapi.ErrorResponse{}                           // want
	_ = openapi.GetPorts503JSONResponse{}                 // want
	_ = openapi.GetTide500JSONResponse{}                  // want
	type alias = openapi.ErrorJSONResponse                // want
	_ = alias{}
	f := c.JSON // want
	_ = f
	_ = openapi.NewStrictHandler // want
	_ = gin.Default              // want
}
