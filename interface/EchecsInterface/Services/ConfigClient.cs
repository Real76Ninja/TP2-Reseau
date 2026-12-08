using System;
using System.IO;
using System.Text.Json;

namespace EchecsInterface.Services;

/// <summary>
/// Lit dans le fichier de configuration du client Go ce dont l'interface a besoin :
/// le port de la WebSocket locale et l'emplacement du fichier de jeton local.
/// L'interface ne lit rien d'autre : elle ne connaît pas le serveur.
/// </summary>
public sealed class ConfigClient
{
    public int PortWebSocket { get; private init; }
    public string FichierJeton { get; private init; } = "";
    public string Chemin { get; private init; } = "";

    public static ConfigClient Charger(string chemin)
    {
        chemin = Path.GetFullPath(chemin);
        using var doc = JsonDocument.Parse(File.ReadAllText(chemin));
        var racine = doc.RootElement;

        if (!racine.TryGetProperty("port_websocket", out var port) || !port.TryGetInt32(out var p) || p is < 1 or > 65535)
            throw new InvalidDataException("port_websocket absent ou invalide");
        if (!racine.TryGetProperty("fichier_jeton", out var f) || string.IsNullOrWhiteSpace(f.GetString()))
            throw new InvalidDataException("fichier_jeton absent");

        // Même règle que le client Go : un chemin relatif part du dossier du fichier de configuration.
        var jeton = f.GetString()!;
        if (!Path.IsPathRooted(jeton))
            jeton = Path.Combine(Path.GetDirectoryName(chemin)!, jeton);

        return new ConfigClient { PortWebSocket = p, FichierJeton = jeton, Chemin = chemin };
    }

    /// <summary>Le nom d'utilisateur enregistré (relu à chaque fois : le client le réécrit après l'inscription).</summary>
    public string? Utilisateur()
    {
        try
        {
            using var doc = JsonDocument.Parse(File.ReadAllText(Chemin));
            return doc.RootElement.TryGetProperty("utilisateur", out var u) ? u.GetString() : null;
        }
        catch (Exception)
        {
            return null;
        }
    }
}
