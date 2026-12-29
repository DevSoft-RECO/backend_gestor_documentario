package auth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DevSoft-RECO/backend-creditos-go/internal/config"
)

type MotherPuesto struct {
	ID     uint   `json:"id"`
	Nombre string `json:"nombre"`
}

func (p *MotherPuesto) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		p.ID = 0
		p.Nombre = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		p.ID = 0
		p.Nombre = strings.TrimSpace(s)
		return nil
	}
	var obj struct {
		ID     uint   `json:"id"`
		Nombre string `json:"nombre"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return err
	}
	p.ID = obj.ID
	p.Nombre = obj.Nombre
	return nil
}

// MotherUserAgencia soporta que la App Madre devuelva `agencia` como null, string, objeto o array vacío.
type MotherUserAgencia struct {
	ID        int     `json:"id"`
	Nombre    string  `json:"nombre"`
	Codigo    *int    `json:"codigo"`
	CodigoT24 *string `json:"codigot24"`
	Direccion *string `json:"direccion"`
}

func (a *MotherUserAgencia) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*a = MotherUserAgencia{}
		return nil
	}

	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		*a = MotherUserAgencia{Nombre: strings.TrimSpace(s)}
		return nil
	}

	if trimmed[0] == '{' {
		var raw struct {
			ID        int             `json:"id"`
			Nombre    string          `json:"nombre"`
			Codigo    json.RawMessage `json:"codigo"`
			CodigoT24 json.RawMessage `json:"codigot24"`
			Direccion *string         `json:"direccion"`
		}
		if err := json.Unmarshal(trimmed, &raw); err != nil {
			return err
		}

		res := MotherUserAgencia{
			ID:        raw.ID,
			Nombre:    raw.Nombre,
			Direccion: raw.Direccion,
		}

		if len(raw.Codigo) > 0 && !bytes.Equal(bytes.TrimSpace(raw.Codigo), []byte("null")) {
			var n int
			if err := json.Unmarshal(raw.Codigo, &n); err == nil {
				res.Codigo = &n
			} else {
				var cs string
				if err := json.Unmarshal(raw.Codigo, &cs); err == nil {
					if parsed, err := strconv.Atoi(strings.TrimSpace(cs)); err == nil {
						res.Codigo = &parsed
					}
				}
			}
		}

		if len(raw.CodigoT24) > 0 && !bytes.Equal(bytes.TrimSpace(raw.CodigoT24), []byte("null")) {
			var cs string
			if err := json.Unmarshal(raw.CodigoT24, &cs); err == nil {
				res.CodigoT24 = &cs
			} else {
				var n int
				if err := json.Unmarshal(raw.CodigoT24, &n); err == nil {
					str := strconv.Itoa(n)
					res.CodigoT24 = &str
				}
			}
		}

		*a = res
		return nil
	}

	*a = MotherUserAgencia{}
	return nil
}

type MotherUserData struct {
	ID                  int               `json:"id"`
	Name                string            `json:"name"`
	Username            string            `json:"username"`
	Email               string            `json:"email"`
	Telefono            string            `json:"telefono"`
	Avatar              string            `json:"avatar"`
	IDAgencia           *int              `json:"idagencia"`
	Roles               interface{}       `json:"roles"`
	Permissions         interface{}       `json:"permissions"`
	Permisos            interface{}       `json:"permisos"`
	PermissionsDetailed interface{}       `json:"permissions_detailed"`
	Puesto              MotherPuesto      `json:"puesto"`
	Agencia             MotherUserAgencia `json:"agencia"`
}

var client = &http.Client{
	Timeout: 15 * time.Second,
}

func FetchUserDataFromMother(authToken string) (*MotherUserData, error) {
	req, err := http.NewRequest("GET", fmt.Sprintf("%s/api/user", config.Envs.MotherAPIURL), nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", authToken)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("la App Madre respondió con status: %d", resp.StatusCode)
	}

	var data MotherUserData
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}

	return &data, nil
}

func FetchPuestosFromMother(authToken string) ([]interface{}, error) {
	req, err := http.NewRequest("GET", fmt.Sprintf("%s/api/puestos", config.Envs.MotherAPIURL), nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", authToken)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("la App Madre (Puestos) respondió con status: %d", resp.StatusCode)
	}

	var data []interface{}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}

	return data, nil
}
