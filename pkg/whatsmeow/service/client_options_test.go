package whatsmeow_service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waAdv"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"
)

var (
	aparelhoDaLoja  = types.NewADJID("5511900000001", 0, 43)
	aparelhoDeOutra = types.NewADJID("5511900000009", 0, 12)
	clientePN       = types.NewJID("5511900000002", types.DefaultUserServer)
	clienteLID      = types.NewJID("100000000000002", types.HiddenUserServer)
)

const idDaMensagem = types.MessageID("3EB0AAAAAAAAAAAAAAAA")

func abrirBancoDeAuth(t *testing.T) *sqlstore.Container {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "auth.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("abrir sqlite: %v", err)
	}
	container := sqlstore.NewWithDB(db, "sqlite", nil)
	if err := container.Upgrade(context.Background()); err != nil {
		t.Fatalf("migrar o banco do whatsmeow: %v", err)
	}
	t.Cleanup(func() { _ = container.Close() })
	return container
}

func parearAparelho(t *testing.T, container *sqlstore.Container, jid types.JID) {
	t.Helper()
	device := container.NewDevice()
	device.ID = &jid
	device.Account = &waAdv.ADVSignedDeviceIdentity{
		Details:             []byte{},
		AccountSignature:    make([]byte, 64),
		AccountSignatureKey: make([]byte, 32),
		DeviceSignature:     make([]byte, 64),
	}
	if err := device.Save(context.Background()); err != nil {
		t.Fatalf("gravar aparelho: %v", err)
	}
}

// Lê o aparelho de novo do banco, como o serviço faz ao subir depois de um reinício.
func carregarAparelho(t *testing.T, container *sqlstore.Container, jid types.JID) *store.Device {
	t.Helper()
	device, err := container.GetDevice(context.Background(), jid)
	if err != nil || device == nil {
		t.Fatalf("carregar aparelho %s: %v", jid, err)
	}
	return device
}

func novoCliente(device *store.Device, configurar bool) *whatsmeow.Client {
	client := whatsmeow.NewClient(device, nil)
	if configurar {
		configureClient(client)
	}
	return client
}

func guardarEnvio(t *testing.T, client *whatsmeow.Client, chat types.JID) {
	t.Helper()
	msg := &waE2E.Message{Conversation: proto.String("Sentimos sua falta!")}
	if err := client.DangerousInternals().AddRecentMessage(context.Background(), chat, idDaMensagem, msg, nil); err != nil {
		t.Fatalf("guardar envio: %v", err)
	}
}

func pedirReenvio(client *whatsmeow.Client, chat types.JID, id types.MessageID) (*whatsmeow.RecentMessage, error) {
	receipt := &events.Receipt{
		MessageSource: types.MessageSource{Chat: chat, Sender: aparelhoDaLoja.ToNonAD(), IsFromMe: true},
		Type:          types.ReceiptTypeRetry,
	}
	return client.DangerousInternals().GetMessageForRetry(context.Background(), receipt, id)
}

func TestConfigureClientLigaOBufferDeReenvio(t *testing.T) {
	client := novoCliente(abrirBancoDeAuth(t).NewDevice(), true)

	if !client.UseRetryMessageStore {
		t.Error("UseRetryMessageStore deveria estar ligado")
	}
	if client.EnableAutoReconnect {
		t.Error("a reconexão automática deveria continuar desligada")
	}
	if !client.AutoTrustIdentity {
		t.Error("AutoTrustIdentity deveria continuar ligado")
	}
}

func TestReenvioAtendidoDepoisDoReinicio(t *testing.T) {
	container := abrirBancoDeAuth(t)
	parearAparelho(t, container, aparelhoDaLoja)
	guardarEnvio(t, novoCliente(carregarAparelho(t, container, aparelhoDaLoja), true), clientePN)

	depoisDoReinicio := novoCliente(carregarAparelho(t, container, aparelhoDaLoja), true)
	msg, err := pedirReenvio(depoisDoReinicio, clientePN, idDaMensagem)

	if err != nil {
		t.Fatalf("pedido de reenvio falhou: %v", err)
	}
	if msg == nil || msg.IsEmpty() {
		t.Fatal("a mensagem deveria vir do banco depois do reinício")
	}
}

func TestReenvioPeloLIDAchaEnvioGuardadoPeloNumero(t *testing.T) {
	container := abrirBancoDeAuth(t)
	parearAparelho(t, container, aparelhoDaLoja)
	if err := container.LIDMap.PutLIDMapping(context.Background(), clienteLID, clientePN); err != nil {
		t.Fatalf("gravar LID do cliente: %v", err)
	}
	guardarEnvio(t, novoCliente(carregarAparelho(t, container, aparelhoDaLoja), true), clientePN)

	depoisDoReinicio := novoCliente(carregarAparelho(t, container, aparelhoDaLoja), true)
	msg, err := pedirReenvio(depoisDoReinicio, clienteLID, idDaMensagem)

	if err != nil || msg == nil || msg.IsEmpty() {
		t.Fatalf("o pedido pelo LID deveria achar o envio feito pelo número (msg=%v, err=%v)", msg, err)
	}
}

func TestReenvioDeMensagemDesconhecidaNaoDevolveNada(t *testing.T) {
	container := abrirBancoDeAuth(t)
	parearAparelho(t, container, aparelhoDaLoja)
	guardarEnvio(t, novoCliente(carregarAparelho(t, container, aparelhoDaLoja), true), clientePN)

	depoisDoReinicio := novoCliente(carregarAparelho(t, container, aparelhoDaLoja), true)
	msg, err := pedirReenvio(depoisDoReinicio, clientePN, "3EB0OUTRAMENSAGEM000")

	if msg != nil {
		t.Fatalf("não deveria achar mensagem com outro id, veio %v", msg)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("esperava sql.ErrNoRows, veio %v", err)
	}
}

// O banco de auth é um só para todas as instâncias: uma loja não pode reenviar o envio de outra.
func TestReenvioNaoMisturaAparelhosDoMesmoBanco(t *testing.T) {
	container := abrirBancoDeAuth(t)
	parearAparelho(t, container, aparelhoDaLoja)
	parearAparelho(t, container, aparelhoDeOutra)
	guardarEnvio(t, novoCliente(carregarAparelho(t, container, aparelhoDaLoja), true), clientePN)

	outraLoja := novoCliente(carregarAparelho(t, container, aparelhoDeOutra), true)
	msg, err := pedirReenvio(outraLoja, clientePN, idDaMensagem)

	if msg != nil || !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("outro aparelho não deveria achar o envio (msg=%v, err=%v)", msg, err)
	}
}

// Sem o buffer o pedido de reenvio só olha o cache em memória, que o reinício apaga.
func TestSemOBufferOReenvioSePerdeNoReinicio(t *testing.T) {
	container := abrirBancoDeAuth(t)
	parearAparelho(t, container, aparelhoDaLoja)
	antes := novoCliente(carregarAparelho(t, container, aparelhoDaLoja), false)
	guardarEnvio(t, antes, clientePN)

	if msg, _ := pedirReenvio(antes, clientePN, idDaMensagem); msg == nil {
		t.Fatal("antes do reinício o cache em memória deveria ter a mensagem")
	}
	depois := novoCliente(carregarAparelho(t, container, aparelhoDaLoja), false)
	if msg, err := pedirReenvio(depois, clientePN, idDaMensagem); msg != nil || err != nil {
		t.Fatalf("sem o buffer, nada deveria voltar depois do reinício (msg=%v, err=%v)", msg, err)
	}
}

// Versões anteriores a 13/07/2026 só endereçam por LID com lid_migration_ts > 0, e a
// cópia que vai ao celular pelo número aparece lá como "Aguardando mensagem".
func TestWhatsmeowEnderecaConversaIndividualSemprePorLID(t *testing.T) {
	gomod, err := os.ReadFile(filepath.Join("..", "..", "..", "go.mod"))
	if err != nil {
		t.Fatalf("ler go.mod: %v", err)
	}
	m := regexp.MustCompile(`go\.mau\.fi/whatsmeow v0\.0\.0-(\d{14})-`).FindSubmatch(gomod)
	if m == nil {
		t.Fatal("versão do whatsmeow não encontrada no go.mod")
	}
	if data := string(m[1]); data < "20260713000000" {
		t.Fatalf("whatsmeow de %s é anterior a 13/07/2026 (send: always use LID for DMs)", data)
	}
}
