# SQL Pocket — Cliente SQL Local-First (Oracle + Multi-SGBD)

Motor em **Go** (`core-go`, driver Oracle puro `go-ora/v2` sem Instant Client, lexer/parser linear $O(N)$ para `.sql`/`.txt`, sessões transacionais com auto-rollback) + Interface **React + TypeScript + Tailwind + CodeMirror 6** (`app/`) com **Cofre Local E2EE** (`AES-256-GCM` + exportar/importar `.vault`) e importador do **Oracle SQL Developer**.

## 1. Subir o Oracle Free 23 (Docker — somente `127.0.0.1`)

```powershell
docker compose up -d --wait
```

| Campo | Valor padrão (dev) | Variável de ambiente |
|---|---|---|
| **Host / Porta** | `127.0.0.1:1521` | — |
| **Service Name** | `FREEPDB1` | — |
| **Usuário / Senha App** | `app_user` / `AppPassword123` | `ORACLE_APP_USER` / `ORACLE_APP_PASSWORD` |
| **Senha SYS/SYSTEM** | `DevPassword123` | `ORACLE_PASSWORD` |
| **Tabela de exemplo** | `app_user.pedidos` | — |

## 2. Rodar a Fase 2 (Ponte Go Local + App React)

Em um terminal (inicia a ponte local em `127.0.0.1:47123` com token de autenticação):
```powershell
Set-Location core-go
$env:SQLPOCKET_TOKEN="dev-local-token"
go run ./cmd/sqlpocketd
```

Em outro terminal (inicia a interface React em `http://127.0.0.1:5173`):
```powershell
Set-Location app
$env:VITE_SQLPOCKET_TOKEN="dev-local-token"
npm run dev
```

> Se você omitir `SQLPOCKET_TOKEN`, o `sqlpocketd` gera um token criptográfico aleatório no console; basta colá-lo no ícone de engrenagem no canto superior direito do app.

## 3. Testes e Validação

### Backend Go (unitários + integração real no Oracle Docker)
```powershell
Set-Location core-go
go vet ./...
$env:ORACLE_TEST_HOST="127.0.0.1"; go test -v -cover ./...
```

### Frontend React (Vitest + TypeScript + Build)
```powershell
Set-Location app
npm test
npm run build
```
