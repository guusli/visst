module RegionsHelper
  COUNTRY_MAPPING = {
    AF: "🇦🇫 Afghanistan",
    AL: "🇦🇱 Albania",
    DZ: "🇩🇿 Algeria",
    AD: "🇦🇩 Andorra",
    AO: "🇦🇴 Angola",
    AG: "🇦🇬 Antigua and Barbuda",
    AR: "🇦🇷 Argentina",
    AM: "🇦🇲 Armenia",
    AU: "🇦🇺 Australia",
    AT: "🇦🇹 Austria",
    AZ: "🇦🇿 Azerbaijan",
    BS: "🇧🇸 Bahamas",
    BH: "🇧🇭 Bahrain",
    BD: "🇧🇩 Bangladesh",
    BB: "🇧🇧 Barbados",
    BY: "🇧🇾 Belarus",
    BE: "🇧🇪 Belgium",
    BZ: "🇧🇿 Belize",
    BJ: "🇧🇯 Benin",
    BT: "🇧🇹 Bhutan",
    BO: "🇧🇴 Bolivia",
    BA: "🇧🇦 Bosnia and Herzegovina",
    BW: "🇧🇼 Botswana",
    BR: "🇧🇷 Brazil",
    BN: "🇧🇳 Brunei",
    BG: "🇧🇬 Bulgaria",
    BF: "🇧🇫 Burkina Faso",
    BI: "🇧🇮 Burundi",
    KH: "🇰🇭 Cambodia",
    CM: "🇨🇲 Cameroon",
    CA: "🇨🇦 Canada",
    CV: "🇨🇻 Cape Verde",
    CF: "🇨🇫 Central African Republic",
    TD: "🇹🇩 Chad",
    CL: "🇨🇱 Chile",
    CN: "🇨🇳 China",
    CO: "🇨🇴 Colombia",
    KM: "🇰🇲 Comoros",
    CG: "🇨🇬 Congo",
    CD: "🇨🇩 Congo, Democratic Republic of the",
    CR: "🇨🇷 Costa Rica",
    CI: "🇨🇮 Côte d'Ivoire",
    HR: "🇭🇷 Croatia",
    CU: "🇨🇺 Cuba",
    CY: "🇨🇾 Cyprus",
    CZ: "🇨🇿 Czech Republic",
    DK: "🇩🇰 Denmark",
    DJ: "🇩🇯 Djibouti",
    DM: "🇩🇲 Dominica",
    DO: "🇩🇴 Dominican Republic",
    EC: "🇪🇨 Ecuador",
    EG: "🇪🇬 Egypt",
    SV: "🇸🇻 El Salvador",
    GQ: "🇬🇶 Equatorial Guinea",
    ER: "🇪🇷 Eritrea",
    EE: "🇪🇪 Estonia",
    ET: "🇪🇹 Ethiopia",
    FJ: "🇫🇯 Fiji",
    FI: "🇫🇮 Finland",
    FR: "🇫🇷 France",
    GA: "🇬🇦 Gabon",
    GM: "🇬🇲 Gambia",
    GE: "🇬🇪 Georgia",
    DE: "🇩🇪 Germany",
    GH: "🇬🇭 Ghana",
    GR: "🇬🇷 Greece",
    GD: "🇬🇩 Grenada",
    GT: "🇬🇹 Guatemala",
    GN: "🇬🇳 Guinea",
    GW: "🇬🇼 Guinea-Bissau",
    GY: "🇬🇾 Guyana",
    HT: "🇭🇹 Haiti",
    HN: "🇭🇳 Honduras",
    HU: "🇭🇺 Hungary",
    IS: "🇮🇸 Iceland",
    IN: "🇮🇳 India",
    ID: "🇮🇩 Indonesia",
    IR: "🇮🇷 Iran",
    IQ: "🇮🇶 Iraq",
    IE: "🇮🇪 Ireland",
    IL: "🇮🇱 Israel",
    IT: "🇮🇹 Italy",
    JM: "🇯🇲 Jamaica",
    JP: "🇯🇵 Japan",
    JO: "🇯🇴 Jordan",
    KZ: "🇰🇿 Kazakhstan",
    KE: "🇰🇪 Kenya",
    KI: "🇰🇮 Kiribati",
    KP: "🇰🇵 North Korea",
    KR: "🇰🇷 South Korea",
    KW: "🇰🇼 Kuwait",
    XK: "🇽🇰 Kosovo",
    KG: "🇰🇬 Kyrgyzstan",
    LA: "🇱🇦 Laos",
    LV: "🇱🇻 Latvia",
    LB: "🇱🇧 Lebanon",
    LS: "🇱🇸 Lesotho",
    LR: "🇱🇷 Liberia",
    LY: "🇱🇾 Libya",
    LI: "🇱🇮 Liechtenstein",
    LT: "🇱🇹 Lithuania",
    LU: "🇱🇺 Luxembourg",
    MK: "🇲🇰 North Macedonia",
    MG: "🇲🇬 Madagascar",
    MW: "🇲🇼 Malawi",
    MY: "🇲🇾 Malaysia",
    MV: "🇲🇻 Maldives",
    ML: "🇲🇱 Mali",
    MT: "🇲🇹 Malta",
    MH: "🇲🇭 Marshall Islands",
    MR: "🇲🇷 Mauritania",
    MU: "🇲🇺 Mauritius",
    MX: "🇲🇽 Mexico",
    FM: "🇫🇲 Micronesia",
    MD: "🇲🇩 Moldova",
    MC: "🇲🇨 Monaco",
    MN: "🇲🇳 Mongolia",
    ME: "🇲🇪 Montenegro",
    MA: "🇲🇦 Morocco",
    MZ: "🇲🇿 Mozambique",
    MM: "🇲🇲 Myanmar",
    NA: "🇳🇦 Namibia",
    NR: "🇳🇷 Nauru",
    NP: "🇳🇵 Nepal",
    NL: "🇳🇱 Netherlands",
    NZ: "🇳🇿 New Zealand",
    NI: "🇳🇮 Nicaragua",
    NE: "🇳🇪 Niger",
    NG: "🇳🇬 Nigeria",
    NO: "🇳🇴 Norway",
    OM: "🇴🇲 Oman",
    PK: "🇵🇰 Pakistan",
    PS: "🇵🇸 Palestine",
    PW: "🇵🇼 Palau",
    PA: "🇵🇦 Panama",
    PG: "🇵🇬 Papua New Guinea",
    PY: "🇵🇾 Paraguay",
    PE: "🇵🇪 Peru",
    PH: "🇵🇭 Philippines",
    PL: "🇵🇱 Poland",
    PT: "🇵🇹 Portugal",
    QA: "🇶🇦 Qatar",
    RO: "🇷🇴 Romania",
    RU: "🇷🇺 Russia",
    RW: "🇷🇼 Rwanda",
    KN: "🇰🇳 Saint Kitts and Nevis",
    LC: "🇱🇨 Saint Lucia",
    VC: "🇻🇨 Saint Vincent and the Grenadines",
    WS: "🇼🇸 Samoa",
    SM: "🇸🇲 San Marino",
    ST: "🇸🇹 Sao Tome and Principe",
    SA: "🇸🇦 Saudi Arabia",
    SN: "🇸🇳 Senegal",
    RS: "🇷🇸 Serbia",
    SC: "🇸🇨 Seychelles",
    SL: "🇸🇱 Sierra Leone",
    SG: "🇸🇬 Singapore",
    SK: "🇸🇰 Slovakia",
    SI: "🇸🇮 Slovenia",
    SB: "🇸🇧 Solomon Islands",
    SO: "🇸🇴 Somalia",
    ZA: "🇿🇦 South Africa",
    SS: "🇸🇸 South Sudan",
    ES: "🇪🇸 Spain",
    LK: "🇱🇰 Sri Lanka",
    SD: "🇸🇩 Sudan",
    SR: "🇸🇷 Suriname",
    SE: "🇸🇪 Sweden",
    CH: "🇨🇭 Switzerland",
    SY: "🇸🇾 Syria",
    TW: "🇹🇼 Taiwan",
    TJ: "🇹🇯 Tajikistan",
    TZ: "🇹🇿 Tanzania",
    TH: "🇹🇭 Thailand",
    TL: "🇹🇱 Timor-Leste",
    TG: "🇹🇬 Togo",
    TO: "🇹🇴 Tonga",
    TT: "🇹🇹 Trinidad and Tobago",
    TN: "🇹🇳 Tunisia",
    TR: "🇹🇷 Turkey",
    TM: "🇹🇲 Turkmenistan",
    TV: "🇹🇻 Tuvalu",
    UG: "🇺🇬 Uganda",
    UA: "🇺🇦 Ukraine",
    AE: "🇦🇪 United Arab Emirates",
    GB: "🇬🇧 United Kingdom",
    US: "🇺🇸 United States",
    UY: "🇺🇾 Uruguay",
    UZ: "🇺🇿 Uzbekistan",
    VU: "🇻🇺 Vanuatu",
    VA: "🇻🇦 Vatican City",
    VE: "🇻🇪 Venezuela",
    VN: "🇻🇳 Vietnam",
    YE: "🇾🇪 Yemen",
    ZM: "🇿🇲 Zambia",
    ZW: "🇿🇼 Zimbabwe"
  }.freeze

  def country_options
    COUNTRY_MAPPING.map { |code, label| [ label, code.to_s ] }
  end

  # tzdata renamed these zones but Rails still maps to the old spelling.
  # Hosts that ship the legacy names as plain zone files would otherwise list
  # both, and TZInfo cannot tell they are the same zone.
  RENAMED_TIMEZONES = { "Europe/Kiev" => "Europe/Kyiv", "Asia/Rangoon" => "Asia/Yangon" }.freeze

  # One option per IANA zone, since Family#timezone stores the identifier and
  # several of Rails' friendly names share one (e.g. Moscow and St. Petersburg).
  # A saved identifier outside the list (e.g. an old spelling) is added, in
  # place of its renamed zone, so it stays selected.
  def timezone_options(current = nil)
    rows = RegionsHelper.timezone_option_rows
    zone = ActiveSupport::TimeZone[current] if current.present?

    if zone && rows.none? { |row| row[:identifier] == current }
      rows = (rows.reject { |row| row[:identifier] == RENAMED_TIMEZONES[current] } << RegionsHelper.timezone_option_row(current, zone))
        .sort_by { |row| [ row[:offset], row[:identifier] ] }
    end

    rows.map { |row| [ row[:label], row[:identifier] ] }
  end

  # Labels use each zone's standard (base) offset, which daylight saving time
  # does not change, so the list only changes with tzdata and is built once per process.
  def self.timezone_option_rows
    @timezone_option_rows ||= begin
      identifiers = TZInfo::Timezone.all_country_zone_identifiers | ActiveSupport::TimeZone.all.map { |tz| tz.tzinfo.identifier }
      identifiers -= RENAMED_TIMEZONES.select { |_, renamed| identifiers.include?(renamed) }.keys

      identifiers
        .filter_map { |identifier| (zone = ActiveSupport::TimeZone[identifier]) && timezone_option_row(identifier, zone) }
        .sort_by { |row| [ row[:offset], row[:identifier] ] }
        .freeze
    end
  end

  def self.timezone_option_row(identifier, zone)
    offset = zone.utc_offset
    { identifier: identifier, offset: offset, label: "(#{ActiveSupport::TimeZone.seconds_to_utc_offset(offset)}) #{identifier.tr("_", " ")}" }
  end
end
