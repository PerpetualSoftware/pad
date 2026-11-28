package store

import (
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestBUG3684_ValidatePasswordCompareWork(t *testing.T) {
	for _, scenario := range []string{"unknown", "app", "empty hash", "wrong password", "right password"} {
		t.Run(scenario, func(t *testing.T) {
			s := testStore(t)
			email, password := "human3684@example.com", "quartz-lantern-otter"
			var storedHash, userID string
			switch scenario {
			case "unknown":
			case "app":
				bot := task3392Bot(t, s, "bug3684-install")
				email, password, storedHash = bot.Email, task3392BotPassword, bot.PasswordHash
			default:
				user := createTestUser(t, s, email, "Human", password)
				storedHash, userID = user.PasswordHash, user.ID
				if scenario == "empty hash" {
					if _, err := s.db.Exec(s.q(`UPDATE users SET password_hash = '' WHERE id = ?`), user.ID); err != nil {
						t.Fatal(err)
					}
					storedHash = ""
				}
				if scenario == "wrong password" {
					password = "wrong-quartz-password"
				}
			}
			var comparedHashes []string
			var costs []int
			s.compareHash = func(hash, plaintext []byte) error {
				comparedHashes = append(comparedHashes, string(hash))
				cost, err := bcrypt.Cost(hash)
				if err != nil {
					t.Errorf("compared hash is invalid: %v", err)
				}
				costs = append(costs, cost)
				return bcrypt.CompareHashAndPassword(hash, plaintext)
			}
			user, err := s.ValidatePassword(email, password)
			if err != nil {
				t.Fatalf("ValidatePassword: %v", err)
			}
			if scenario == "right password" {
				if user == nil || user.ID != userID {
					t.Fatal("correct password did not authenticate the expected user")
				}
			} else if user != nil {
				t.Fatal("invalid principal or password authenticated")
			}
			if len(comparedHashes) != 1 {
				t.Fatalf("compare calls = %d, want 1", len(comparedHashes))
			}
			if costs[0] != bcryptCost {
				t.Errorf("compare cost = %d, want %d", costs[0], bcryptCost)
			}
			if scenario == "app" && comparedHashes[0] == storedHash {
				t.Error("compared the bot's own hash")
			}
			if (scenario == "right password" || scenario == "wrong password") && comparedHashes[0] != storedHash {
				t.Error("real user compare did not use stored hash")
			}
		})
	}
}
