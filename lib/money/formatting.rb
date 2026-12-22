module Money::Formatting
  include ActiveSupport::NumberHelper

  # Currencies that use the South Asian numbering system (lakh/crore).
  # Grouping is decided once in #format_options so every caller (web, exports,
  # API formatted strings) agrees on it.
  INDIAN_GROUPING_CURRENCIES = %w[INR].freeze
  INDIAN_DELIMITER_PATTERN = /(\d+?)(?=(\d\d)+(\d)(?!\d))/.freeze

  FAST_FORMAT_KEYS = %i[unit precision delimiter separator format].freeze
  DELIMITER_REGEX = /(\d)(?=(\d\d\d)+(?!\d))/

  def format(options = {})
    options = options.dup
    indian_grouping = options.delete(:indian_grouping)
    opts = format_options(indian_grouping: indian_grouping).merge(options)

    fast_format(opts) || number_to_currency(amount, opts)
  end
  alias_method :to_s, :format

  def format_options(indian_grouping: nil)
    opts = {
      unit: get_symbol,
      precision: currency.default_precision,
      delimiter: currency.delimiter,
      separator: currency.separator,
      format: currency.default_format
    }

    if currency.iso_code == "EUR"
      opts[:delimiter] = ","
      opts[:separator] = "."
    end

    # Indian grouping always uses Indian punctuation. A currency's own
    # separators can otherwise produce mixed output such as "€12.34.567,00".
    if indian_grouping?(indian_grouping)
      opts.merge!(delimiter_pattern: INDIAN_DELIMITER_PATTERN, delimiter: ",", separator: ".")
    end

    opts
  end

  private
    # number_to_currency resolves its options (several I18n lookups and merges) once per
    # converter on every call. For the options built above this gives the same string;
    # nil leaves the rest (significant digits, stripped zeros, custom keys) to it.
    def fast_format(opts)
      precision, format, unit = opts.values_at(:precision, :format, :unit)
      return unless (opts.keys - FAST_FORMAT_KEYS).empty? && precision.is_a?(Integer) && precision >= 0 &&
        format.is_a?(String) && unit.is_a?(String) && amount.finite?

      number_i18n = I18n.translate(:"number.format", default: {})
      currency_i18n = number_i18n.merge(I18n.translate(:"number.currency.format", default: {}))
      return if currency_i18n[:significant] || currency_i18n[:strip_insignificant_zeros]

      precision_i18n = number_i18n.merge(I18n.translate(:"number.precision.format", default: {}))
      return if currency_i18n.key?(:delimiter_pattern) || precision_i18n.key?(:delimiter_pattern)

      round_mode = currency_i18n.fetch(:round_mode) { precision_i18n.fetch(:round_mode, :default) }

      number = amount
      if number.negative?
        number = number.abs
        format = "-#{format}" if number * 10**precision >= 0.5
      end

      rounded = number.round(precision, round_mode.to_sym)
      whole, fraction = rounded.abs.to_s("F").split(".", 2)
      whole = whole.gsub(DELIMITER_REGEX) { "#{$1}#{opts[:delimiter]}" }
      number_s = precision.zero? ? whole : "#{whole}#{opts[:separator]}#{(fraction + "0" * precision)[0, precision]}"

      format.gsub("%n", number_s).gsub("%u", unit)
    end

    # Explicit :indian_grouping wins; otherwise it follows the currency (INR).
    def indian_grouping?(override)
      override.nil? ? INDIAN_GROUPING_CURRENCIES.include?(currency.iso_code) : override
    end

    def get_symbol
      if currency.symbol == "$" && currency.iso_code != "USD"
        [ currency.iso_code.first(2), currency.symbol ].join
      else
        currency.symbol
      end
    end
end
