package cashu

import (
	"encoding/json"
	"log"
	"os"
)

// StoreInWallet appends the token to the wallet JSONL file.
func StoreInWallet(tokenStr string, tokenData *TokenData, walletFile string) {
	entry := map[string]interface{}{
		"ts":     tokenData.Mint, // placeholder, caller should set ts
		"mint":   tokenData.Mint,
		"amount": tokenData.Amount,
		"unit":   tokenData.Unit,
		"token":  tokenStr,
	}
	f, err := os.OpenFile(walletFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	line, _ := json.Marshal(entry)
	f.WriteString(string(line) + "\n")
	log.Printf("Wallet +%d %s from %s", tokenData.Amount, tokenData.Unit, tokenData.Mint)
}
