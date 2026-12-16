using System.Linq;
using System.Text.Json;
using Avalonia;
using Avalonia.Headless;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using EchecsInterface.ViewModels;
using EchecsInterface.Views;

[assembly: AvaloniaTestApplication(typeof(EchecsInterface.Tests.AppDeTest))]

namespace EchecsInterface.Tests;

public static class AppDeTest
{
    public static AppBuilder BuildAvaloniaApp() => AppBuilder.Configure<App>()
        .UseSkia()
        .UseHeadless(new AvaloniaHeadlessPlatformOptions { UseHeadlessDrawing = false });
}

/// <summary>L'interface sans réseau : on lui donne des messages du client Go et on regarde l'état.</summary>
public class InterfaceSansReseau
{
    private static void Recevoir(MainViewModel vm, string json) =>
        vm.Traiter(JsonDocument.Parse(json).RootElement.Clone());

    private static CaseVM Case(MainViewModel vm, string nom) => vm.Cases.Single(c => c.Nom == nom);

    private const string Partie = "6f1c2a9e-0b7d-4c3e-9a51-2d8f4e7b1c03";

    [AvaloniaFact]
    public void PlateauConstruitDepuisLaFen()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"blancs","position":"rnbqkbnr/pppppppp/8/8/4P3/8/PPPP1PPP/RNBQKBNR b KQkq - 0 1"}""");
        Assert.Equal("a8", vm.Cases[0].Nom); // les blancs voient leur camp en bas
        Assert.Equal('P', Case(vm, "e4").Piece);
        Assert.Equal(' ', Case(vm, "e2").Piece);
        Assert.Equal('k', Case(vm, "e8").Piece);
        Assert.Contains("noirs", vm.TexteTour);
    }

    [AvaloniaFact]
    public void LesNoirsVoientLeurCampEnBas()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"noirs","position":"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"}""");
        Assert.Equal("h1", vm.Cases[0].Nom);
        Assert.Equal("a8", vm.Cases[63].Nom);
    }

    [AvaloniaFact]
    public void CoupRefuseRemetLaPiece()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"blancs","position":"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"}""");
        Case(vm, "e2").Cliquer.Execute(null);
        Assert.True(Case(vm, "e2").Selectionnee);
        Recevoir(vm, $$"""{"type":"coups_possibles","partie":"{{Partie}}","coups":["e2e3","e2e4"]}""");
        Assert.True(Case(vm, "e4").Possible);
        Assert.False(Case(vm, "e5").Possible);

        Case(vm, "e4").Cliquer.Execute(null); // affiché tout de suite
        Assert.Equal('P', Case(vm, "e4").Piece);
        Recevoir(vm, """{"type":"resultat","demande":"jouer","succes":false,"code":7,"message":"x"}""");
        Assert.Equal('P', Case(vm, "e2").Piece); // remise à sa case de départ
        Assert.Equal(' ', Case(vm, "e4").Piece);
        Assert.Equal("Ce n'est pas votre tour.", vm.Message);
    }

    [AvaloniaFact]
    public void PromotionDemandeLaPiece()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"blancs","position":"8/4P3/8/8/8/8/k7/4K3 w - - 0 1"}""");
        Case(vm, "e7").Cliquer.Execute(null);
        Recevoir(vm, $$"""{"type":"coups_possibles","partie":"{{Partie}}","coups":["e7e8q","e7e8r","e7e8b","e7e8n"]}""");
        Case(vm, "e8").Cliquer.Execute(null);
        Assert.True(vm.PromotionVisible);
        vm.PromouvoirCommand.Execute("n");
        Assert.False(vm.PromotionVisible);
        Assert.Equal('P', Case(vm, "e8").Piece); // en attente de la réponse du serveur
    }

    [AvaloniaFact]
    public void InvitationEtFinDePartie()
    {
        var vm = new MainViewModel(null, "essai");
        Recevoir(vm, $$$"""{"type":"invitation","partie":"{{{Partie}}}","adversaire":{"uuid":"x","utilisateur":"tour-vive-1234"}}""");
        Assert.Single(vm.Invitations);
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"noirs","position":"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"}""");
        Assert.Empty(vm.Invitations);
        Recevoir(vm, $$"""{"type":"nulle_proposee","partie":"{{Partie}}"}""");
        Assert.True(vm.NulleProposee);
        Recevoir(vm, $$"""{"type":"coup","partie":"{{Partie}}","joueur":"adversaire","coup":"d8h4","etat":"mat","position":"rnb1kbnr/pppp1ppp/8/4p3/6Pq/5P2/PPPPP2P/RNBQKBNR w KQkq - 1 3"}""");
        Recevoir(vm, $$"""{"type":"fin","partie":"{{Partie}}","etat":"mat"}""");
        Assert.True(vm.Terminee);
        Assert.False(vm.EnCours);
        Assert.Equal("Échec et mat : les noirs gagnent", vm.TexteTour);
    }

    [AvaloniaFact]
    public void InterfaceRouverteDejaIdentifiee()
    {
        var vm = new MainViewModel(null, "essai");
        Assert.False(vm.Authentifie);
        Recevoir(vm, """{"type":"serveur","connecte":true}""");
        Assert.True(vm.Authentifie); // le client Go a toujours sa session : pas d'écran de connexion
    }

    [AvaloniaFact]
    public void FenetreDePromotion()
    {
        var vm = new MainViewModel(null, "essai");
        var f = new MainWindow { DataContext = vm };
        f.Show();
        Recevoir(vm, $$"""{"type":"debut","partie":"{{Partie}}","couleur":"noirs","position":"4k3/8/8/8/8/8/3p4/K7 b - - 0 1"}""");
        Case(vm, "d2").Cliquer.Execute(null);
        Recevoir(vm, $$"""{"type":"coups_possibles","partie":"{{Partie}}","coups":["d2d1q","d2d1r","d2d1b","d2d1n"]}""");
        Case(vm, "d1").Cliquer.Execute(null);
        Dispatcher.UIThread.RunJobs();

        var fenetre = Assert.IsType<ChoixPromotion>(Assert.Single(f.OwnedWindows));
        var cavalier = Avalonia.Controls.ControlExtensions.FindControl<Avalonia.Controls.Button>(fenetre, "cavalier")!;
        Assert.Equal("♞", ((Avalonia.Controls.TextBlock)cavalier.Content!).Text); // pièces noires
        cavalier.RaiseEvent(new Avalonia.Interactivity.RoutedEventArgs(Avalonia.Controls.Button.ClickEvent));
        Dispatcher.UIThread.RunJobs();

        Assert.Empty(f.OwnedWindows);
        Assert.False(vm.PromotionVisible);
        Assert.Equal('p', Case(vm, "d1").Piece); // coup envoyé (affiché en attendant la réponse)
        f.Close();
    }
}
