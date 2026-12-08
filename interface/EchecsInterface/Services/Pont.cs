using System;
using System.IO;
using System.Net.WebSockets;
using System.Text.Json;
using System.Threading;
using System.Threading.Tasks;
using Avalonia.Threading;

namespace EchecsInterface.Services;

/// <summary>
/// Lien avec la WebSocket locale du client Go (ws://127.0.0.1:port/ws).
/// Le premier message est le jeton local. Les messages reçus sont remis sur le fil de l'interface.
/// Si le client Go disparaît, on réessaie toutes les deux secondes.
/// </summary>
public sealed class Pont
{
    private readonly ConfigClient _config;
    private readonly SemaphoreSlim _envoi = new(1, 1);
    private ClientWebSocket? _ws;

    /// <summary>Un message JSON du client Go (sur le fil de l'interface).</summary>
    public event Action<JsonElement>? Recu;

    /// <summary>Le lien avec le client Go est établi (true) ou perdu (false).</summary>
    public event Action<bool>? Lien;

    public Pont(ConfigClient config) => _config = config;

    public async Task Boucle(CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            try
            {
                using var ws = new ClientWebSocket();
                ws.Options.KeepAliveInterval = TimeSpan.FromSeconds(20);
                await ws.ConnectAsync(new Uri($"ws://127.0.0.1:{_config.PortWebSocket}/ws"), ct);
                var jeton = (await File.ReadAllTextAsync(_config.FichierJeton, ct)).Trim();
                _ws = ws;
                await Envoyer(new { type = "jeton", valeur = jeton });
                Dispatcher.UIThread.Post(() => Lien?.Invoke(true));
                await Lire(ws, ct);
            }
            catch (OperationCanceledException)
            {
                return;
            }
            catch (Exception)
            {
                // Client Go absent, jeton illisible ou connexion fermée : on réessaie.
            }

            _ws = null;
            Dispatcher.UIThread.Post(() => Lien?.Invoke(false));
            try
            {
                await Task.Delay(TimeSpan.FromSeconds(2), ct);
            }
            catch (OperationCanceledException)
            {
                return;
            }
        }
    }

    private async Task Lire(ClientWebSocket ws, CancellationToken ct)
    {
        var tampon = new byte[16 * 1024];
        using var message = new MemoryStream();
        while (ws.State == WebSocketState.Open)
        {
            message.SetLength(0);
            WebSocketReceiveResult r;
            do
            {
                r = await ws.ReceiveAsync(tampon, ct);
                if (r.MessageType == WebSocketMessageType.Close)
                    return;
                if (message.Length + r.Count > 1 << 20)
                    throw new InvalidDataException("message trop long");
                message.Write(tampon, 0, r.Count);
            } while (!r.EndOfMessage);

            JsonElement element;
            try
            {
                using var doc = JsonDocument.Parse(message.ToArray());
                element = doc.RootElement.Clone();
            }
            catch (JsonException)
            {
                continue;
            }
            if (element.ValueKind == JsonValueKind.Object)
                Dispatcher.UIThread.Post(() => Recu?.Invoke(element));
        }
    }

    /// <summary>Envoie un objet en JSON ; retourne false si le client Go n'est pas joint.</summary>
    public async Task<bool> Envoyer(object demande)
    {
        var ws = _ws;
        if (ws is not { State: WebSocketState.Open })
            return false;
        var octets = JsonSerializer.SerializeToUtf8Bytes(demande);
        await _envoi.WaitAsync();
        try
        {
            await ws.SendAsync(octets, WebSocketMessageType.Text, true, CancellationToken.None);
            return true;
        }
        catch (Exception)
        {
            return false;
        }
        finally
        {
            _envoi.Release();
        }
    }
}
