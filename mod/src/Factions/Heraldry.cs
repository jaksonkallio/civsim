using System.Text.Json;

namespace Realmkeeper.Factions;

/// <summary>
/// The colours and crests players may choose for their factions, loaded from heraldry.json. The
/// stats site embeds the same file, so both sides agree on the names; the mod only stores and
/// sends names, and the site decides how they look.
/// </summary>
public sealed class Heraldry
{
    public const int MaxMottoLength = 80;

    public sealed record ColorDef(string Name, string Label, string Group, string Hex);
    public sealed record CrestDef(string Name, string Label, string Glyph);

    private sealed class Doc
    {
        public List<ColorDef> Colors { get; set; } = new();
        public List<CrestDef> Crests { get; set; } = new();
    }

    public IReadOnlyList<ColorDef> Colors { get; }
    public IReadOnlyList<CrestDef> Crests { get; }

    private readonly Dictionary<string, ColorDef> _colors;
    private readonly Dictionary<string, CrestDef> _crests;

    private Heraldry(Doc doc)
    {
        Colors = doc.Colors;
        Crests = doc.Crests;
        _colors = doc.Colors.ToDictionary(c => c.Name, StringComparer.OrdinalIgnoreCase);
        _crests = doc.Crests.ToDictionary(c => c.Name, StringComparer.OrdinalIgnoreCase);
    }

    public static Heraldry Load()
    {
        using var stream = typeof(Heraldry).Assembly.GetManifestResourceStream("Realmkeeper.heraldry.json")
            ?? throw new InvalidOperationException("heraldry.json is missing from the mod assembly");
        var doc = JsonSerializer.Deserialize<Doc>(stream, new JsonSerializerOptions { PropertyNameCaseInsensitive = true })
            ?? throw new InvalidOperationException("heraldry.json is empty");
        return new Heraldry(doc);
    }

    public bool TryGetColor(string name, out ColorDef color) => _colors.TryGetValue(name, out color!);
    public bool TryGetCrest(string name, out CrestDef crest) => _crests.TryGetValue(name, out crest!);

    /// <summary>Collapses whitespace, drops control characters and markup brackets, caps the length.</summary>
    public static string CleanMotto(string text)
    {
        var chars = text.Select(c => char.IsControl(c) || c == '<' || c == '>' ? ' ' : c).ToArray();
        var cleaned = string.Join(' ', new string(chars).Split(' ', StringSplitOptions.RemoveEmptyEntries));
        return cleaned.Length > MaxMottoLength ? cleaned[..MaxMottoLength].TrimEnd() : cleaned;
    }
}
