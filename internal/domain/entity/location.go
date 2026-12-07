package entity

import (
	"time"

	"github.com/google/uuid"
)

type LocationType string

const (
	LocationTypeShore    LocationType = "SHORE"
	LocationTypeSurf     LocationType = "SURF"
	LocationTypePort     LocationType = "PORT"
	LocationTypeRiver    LocationType = "RIVER"
	LocationTypeLake     LocationType = "LAKE"
	LocationTypeOffshore LocationType = "OFFSHORE"
	LocationTypeOther    LocationType = "OTHER"
)

type Location struct {
	ID           uuid.UUID
	Name         string
	Latitude     float64
	Longitude    float64
	Region       *string
	Prefecture   *string
	LocationType LocationType
	PortID       *uuid.UUID
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type Port struct {
	ID             uuid.UUID
	Name           string
	PrefectureCode string
	PrefectureName *string
	PortCode       string
	Latitude       *float64
	Longitude      *float64
	CreatedAt      time.Time
}

type LocationSearchResult struct {
	PlaceID           string
	Name              string // 上流に無ければ空
	FormattedAddress  string
	Latitude          float64
	Longitude         float64
	AddressComponents AddressComponents
	LocationType      string
}

// AddressComponents は住所の構成要素。上流に無い項目は空。
type AddressComponents struct {
	Country    string
	Prefecture string
	City       string
	Street     string
}
