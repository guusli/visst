class AddRowsCountToImports < ActiveRecord::Migration[7.2]
  def up
    add_column :imports, :rows_count, :integer, default: 0, null: false

    say_with_time "Backfilling rows_count for imports" do
      execute <<~SQL
        UPDATE imports SET rows_count = (SELECT COUNT(*) FROM import_rows WHERE import_rows.import_id = imports.id)
      SQL
    end
  end

  def down
    remove_column :imports, :rows_count
  end
end
