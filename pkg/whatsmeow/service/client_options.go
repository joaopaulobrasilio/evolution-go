package whatsmeow_service

import "go.mau.fi/whatsmeow"

func configureClient(client *whatsmeow.Client) {
	client.EnableAutoReconnect = false
	client.AutoTrustIdentity = true
	// O celular pede reenvio da cópia que não decifrou. Guardar o envio no banco
	// atende o pedido mesmo depois de um reinício, quando o cache em memória já se perdeu.
	client.UseRetryMessageStore = true
}
