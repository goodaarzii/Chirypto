package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	maximumPasswordLength = 1024
	maximumMemoryKiB      = 128 * 1024
)

type Parameters struct {
	Memory      uint32
	Iterations  uint32
	Parallelism uint8
	SaltLength  uint32
	KeyLength   uint32
}

func DefaultParameters() Parameters {
	return Parameters{Memory: 64 * 1024, Iterations: 3, Parallelism: 1, SaltLength: 16, KeyLength: 32}
}

type Hasher struct {
	parameters Parameters
}

func New(parameters Parameters) (*Hasher, error) {
	if err := validateParameters(parameters); err != nil {
		return nil, err
	}
	return &Hasher{parameters: parameters}, nil
}

func (h *Hasher) Hash(value []byte) (string, error) {
	if len(value) > maximumPasswordLength {
		return "", errors.New("password exceeds maximum length")
	}
	salt := make([]byte, h.parameters.SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	hash := argon2.IDKey(value, salt, h.parameters.Iterations, h.parameters.Memory, h.parameters.Parallelism, h.parameters.KeyLength)
	return fmt.Sprintf("argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		h.parameters.Memory,
		h.parameters.Iterations,
		h.parameters.Parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash)), nil
}

func (h *Hasher) Verify(value []byte, encoded string) bool {
	if len(value) > maximumPasswordLength {
		return false
	}
	parameters, salt, expected, err := parse(encoded)
	if err != nil {
		return false
	}
	actual := argon2.IDKey(value, salt, parameters.Iterations, parameters.Memory, parameters.Parallelism, uint32(len(expected)))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

func parse(encoded string) (Parameters, []byte, []byte, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != "argon2id" || parts[1] != "v=19" {
		return Parameters{}, nil, nil, errors.New("unsupported password hash encoding")
	}
	parameterParts := strings.Split(parts[2], ",")
	if len(parameterParts) != 3 {
		return Parameters{}, nil, nil, errors.New("invalid password hash parameters")
	}
	values := make(map[string]uint64, 3)
	for _, part := range parameterParts {
		key, value, ok := strings.Cut(part, "=")
		if !ok || (key != "m" && key != "t" && key != "p") {
			return Parameters{}, nil, nil, errors.New("invalid password hash parameters")
		}
		if _, exists := values[key]; exists {
			return Parameters{}, nil, nil, errors.New("duplicate password hash parameter")
		}
		parsed, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return Parameters{}, nil, nil, errors.New("invalid password hash parameters")
		}
		values[key] = parsed
	}
	if len(values) != 3 {
		return Parameters{}, nil, nil, errors.New("missing password hash parameter")
	}
	parameters := Parameters{Memory: uint32(values["m"]), Iterations: uint32(values["t"]), Parallelism: uint8(values["p"]), SaltLength: 16}
	if values["p"] > 255 || validateStoredParameters(parameters) != nil {
		return Parameters{}, nil, nil, errors.New("password hash parameters exceed supported bounds")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return Parameters{}, nil, nil, errors.New("invalid password hash salt")
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(expected) < 16 || len(expected) > 64 {
		return Parameters{}, nil, nil, errors.New("invalid password hash key")
	}
	return parameters, salt, expected, nil
}

func validateParameters(parameters Parameters) error {
	if parameters.Memory < 8*uint32(parameters.Parallelism) || parameters.Memory > maximumMemoryKiB ||
		parameters.Iterations < 1 || parameters.Iterations > 10 || parameters.Parallelism < 1 || parameters.Parallelism > 4 ||
		parameters.SaltLength < 8 || parameters.SaltLength > 64 || parameters.KeyLength < 16 || parameters.KeyLength > 64 {
		return errors.New("invalid Argon2id parameters")
	}
	return nil
}

func validateStoredParameters(parameters Parameters) error {
	if parameters.Memory < 8*uint32(parameters.Parallelism) || parameters.Memory > maximumMemoryKiB ||
		parameters.Iterations < 1 || parameters.Iterations > 10 || parameters.Parallelism < 1 || parameters.Parallelism > 4 {
		return errors.New("unsupported Argon2id parameters")
	}
	return nil
}
